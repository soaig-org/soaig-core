package ingress

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

const (
	// settle groups the changes that come together, such as the ones of a deployment.
	settle = time.Second
	// resync is how often everything is checked again: the secrets, which are not followed,
	// and what somebody else changed.
	resync = time.Minute
	retry  = 5 * time.Second
	// Kubernetes forgets the events after an hour.
	repeatWarnings = 50 * time.Minute
)

// Controller keeps a workspace and the Ingress objects of a cluster together.
type Controller struct {
	Kubernetes *kubernetes.Client
	Admin      *Admin
	// Class is the ingressClassName of the objects to serve.
	Class string
	// GatewayController is the controllerName of the GatewayClass objects to serve. Empty when
	// nobody wants the Gateway API, whose objects are then not read.
	GatewayController string
	// Domain is the one of the cluster, such as cluster.local.
	Domain string
	// Published is the service of the gateways, as "namespace/name". Its address becomes the
	// one of each Ingress and of each Gateway. Empty when nobody needs it.
	Published string
	Logger    *slog.Logger

	mu sync.Mutex
	cluster

	// applied is the last plan, and outcome the same one after the answers of the control plane.
	applied, outcome *plan
	warned           map[string]warning
}

type warning struct {
	messages []string
	at       time.Time
}

// Run serves until ctx ends.
func (c *Controller) Run(ctx context.Context) {
	wake := make(chan struct{}, 1)
	var followers sync.WaitGroup
	defer followers.Wait()
	followers.Go(func() { follow(ctx, c, kubernetes.IngressesPath, &c.ingresses, wake) })
	followers.Go(func() { follow(ctx, c, kubernetes.ServicesPath, &c.services, wake) })
	if c.GatewayController != "" {
		followers.Go(func() { follow(ctx, c, kubernetes.GatewayClassesPath, &c.classes, wake) })
		followers.Go(func() { follow(ctx, c, kubernetes.GatewaysPath, &c.gateways, wake) })
		followers.Go(func() { follow(ctx, c, kubernetes.HTTPRoutesPath, &c.httpRoutes, wake) })
		followers.Go(func() { follow(ctx, c, kubernetes.ReferenceGrantsPath, &c.grants, wake) })
		followers.Go(func() { follow(ctx, c, kubernetes.NamespacesPath, &c.namespaces, wake) })
	}
	c.Logger.Info("ingress controller started", "class", c.Class, "gateway_controller", c.GatewayController, "workspace", c.Admin.Workspace)
	next := time.NewTimer(resync)
	for {
		everything := false
		select {
		case <-ctx.Done():
			return
		case <-wake:
			sleep(ctx, settle)
		case <-next.C:
			everything = true
		}
		next.Reset(resync)
		if err := c.reconcile(ctx, everything); err != nil && ctx.Err() == nil {
			c.Logger.Error("the workspace does not follow the cluster, next attempt soon", "error", err)
			c.applied = nil
			next.Reset(retry)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// follow keeps a collection of the cluster in target, and survives a lost connection.
func follow[T kubernetes.Object](ctx context.Context, c *Controller, path string, target *[]T, wake chan<- struct{}) {
	keep := func(objects []T) {
		c.mu.Lock()
		*target = append([]T{}, objects...) // never nil: the cluster answered
		c.mu.Unlock()
		select {
		case wake <- struct{}{}:
		default: // already due
		}
	}
	for ctx.Err() == nil {
		err := kubernetes.Follow(ctx, c.Kubernetes, path, keep)
		switch {
		case err == nil || ctx.Err() != nil:
		case kubernetes.IsMissing(err): // without its definition, no object can exist
			c.Logger.Warn("the cluster does not know these objects: install the Gateway API", "path", path)
			keep(nil)
			sleep(ctx, resync)
		default:
			c.Logger.Warn("lost the changes of the cluster", "path", path, "error", err)
			sleep(ctx, retry)
		}
	}
}

// isComplete tells whether the cluster gave every list. An incomplete view would remove APIs
// that work.
func (c *cluster) isComplete(gatewayAPI bool) bool {
	if c.ingresses == nil || c.services == nil {
		return false
	}
	return !gatewayAPI || c.classes != nil && c.gateways != nil && c.httpRoutes != nil && c.grants != nil && c.namespaces != nil
}

// reconcile brings the workspace to the state of the cluster, then tells people what it did.
// Without everything, it leaves a workspace that nothing changes.
func (c *Controller) reconcile(ctx context.Context, everything bool) error {
	c.mu.Lock()
	found := c.cluster
	c.mu.Unlock()
	if !found.isComplete(c.GatewayController != "") {
		return nil
	}
	published := found.published(c.Published)
	o := options{class: c.Class, gatewayController: c.GatewayController, domain: c.Domain, ports: portsOf(published)}
	mine := found.served(c.Class)
	c.publish(ctx, mine, published)
	wanted, seen := translate(found, o)
	var err error
	if everything || !reflect.DeepEqual(wanted, c.applied) {
		held, failure := c.readSecrets(ctx, wanted)
		wanted.nameHosts(held)
		if err := c.apply(ctx, wanted); err != nil {
			return err
		}
		c.applied, _ = translate(found, o) // apply changed wanted
		c.outcome = wanted
		if !everything {
			c.Logger.Info("the workspace follows the cluster", "ingresses", len(mine), "routes", len(wanted.routes))
		}
		err = errors.Join(failure, c.giveCertificates(ctx, wanted, held))
		c.warn(ctx, mine, wanted.warnings)
	}
	c.tell(ctx, seen, published)
	return err
}

// apply gives the plan to the workspace, without what the control plane refuses: the
// mistake of one Ingress does not stop the others.
func (c *Controller) apply(ctx context.Context, wanted *plan) error {
	current, err := c.read(ctx)
	if err != nil {
		return err
	}
	current.dropConflicts(wanted)
	for {
		err := c.Admin.apply(ctx, current.merge(wanted))
		problems := problemsOf(err)
		if len(problems) == 0 {
			return err
		}
		if !removeRefused(wanted, problems) && !current.keepAll() {
			return err
		}
	}
}

// removeRefused tells whether something of the plan was the cause.
func removeRefused(wanted *plan, problems []config.Problem) bool {
	removed := false
	for _, problem := range problems {
		kind, name, _ := strings.Cut(problem.Entity, "/")
		reason := strings.TrimPrefix(problem.Path+": "+problem.Message, ": ")
		if _, planned := wanted.routes[name]; planned && kind == string(config.KindRoute) {
			wanted.drop(name, reason)
			removed = true
		}
		if own, planned := wanted.plugins[name]; planned && kind == string(config.KindPlugin) {
			wanted.drop(own.Route, reason)
			removed = true
		}
		if _, planned := wanted.services[name]; planned && kind == string(config.KindService) {
			wanted.dropService(name, reason)
			removed = true
		}
	}
	return removed
}

// published returns the service of the gateways, or nil.
func (c cluster) published(key string) *kubernetes.Service {
	at := slices.IndexFunc(c.services, func(s kubernetes.Service) bool { return s.Key() == key })
	if at < 0 {
		return nil
	}
	return &c.services[at]
}

// addressesOf returns where the clients call the gateways.
func addressesOf(published *kubernetes.Service) []kubernetes.Address {
	addresses := published.Status.LoadBalancer.Ingress
	if len(addresses) == 0 && published.Spec.Type != "LoadBalancer" {
		return []kubernetes.Address{{IP: published.Spec.ClusterIP}}
	}
	return addresses
}

// portsOf returns the ports of the gateways, by scheme: their names in the service.
func portsOf(published *kubernetes.Service) map[string]int {
	if published == nil {
		return map[string]int{"http": 80, "https": 443}
	}
	ports := map[string]int{}
	for _, port := range published.Spec.Ports {
		if port.Name == "http" || port.Name == "https" {
			ports[port.Name] = port.Port
		}
	}
	return ports
}

// publish writes the address of the gateways in each Ingress.
func (c *Controller) publish(ctx context.Context, ingresses []kubernetes.Ingress, published *kubernetes.Service) {
	if published == nil {
		return
	}
	addresses := addressesOf(published)
	for _, ingress := range ingresses {
		if slices.Equal(addresses, ingress.Status.LoadBalancer.Ingress) {
			continue
		}
		if err := c.Kubernetes.PublishIngress(ctx, ingress.Meta, addresses); err != nil {
			c.Logger.Warn("cannot write the address of an Ingress", "ingress", ingress.Key(), "error", err)
		}
	}
}

// warn tells people what is wrong with their Ingress, once.
func (c *Controller) warn(ctx context.Context, ingresses []kubernetes.Ingress, warnings map[string][]string) {
	told := map[string]warning{}
	for _, ingress := range ingresses {
		key := ingress.Key()
		messages := slices.Sorted(slices.Values(warnings[key]))
		before := c.warned[key]
		if len(messages) == 0 {
			continue
		}
		if slices.Equal(messages, before.messages) && time.Since(before.at) < repeatWarnings {
			told[key] = before
			continue
		}
		c.Logger.Warn("an Ingress has a problem", "ingress", key, "problems", messages)
		for _, message := range messages {
			if err := c.Kubernetes.WarnIngress(ctx, ingress.Meta, "SoaigIngress", message); err != nil {
				c.Logger.Warn("cannot write an event", "ingress", key, "error", err)
			}
		}
		told[key] = warning{messages, time.Now()}
	}
	c.warned = told
}
