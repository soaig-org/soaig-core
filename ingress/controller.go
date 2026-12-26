package ingress

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/soaig-org/soaig-core/internal/certificates"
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
	// Domain is the one of the cluster, such as cluster.local.
	Domain string
	// Published is the service of the gateways, as "namespace/name". Its address becomes the
	// one of each Ingress. Empty when nobody needs it.
	Published string
	Logger    *slog.Logger

	mu sync.Mutex
	// ingresses and services are nil until the cluster gave them.
	ingresses []kubernetes.Ingress
	services  []kubernetes.Service

	applied *plan
	warned  map[string]warning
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
	c.Logger.Info("ingress controller started", "class", c.Class, "workspace", c.Admin.Workspace)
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
	for ctx.Err() == nil {
		err := kubernetes.Follow(ctx, c.Kubernetes, path, func(objects []T) {
			c.mu.Lock()
			*target = append([]T{}, objects...) // never nil: the cluster answered
			c.mu.Unlock()
			select {
			case wake <- struct{}{}:
			default: // already due
			}
		})
		if err != nil && ctx.Err() == nil {
			c.Logger.Warn("lost the changes of the cluster", "path", path, "error", err)
			sleep(ctx, retry)
		}
	}
}

// reconcile brings the workspace to the state of the cluster. Without everything, it stops
// when nothing changed since the last time.
func (c *Controller) reconcile(ctx context.Context, everything bool) error {
	c.mu.Lock()
	ingresses, services := c.ingresses, c.services
	c.mu.Unlock()
	if ingresses == nil || services == nil {
		return nil // an incomplete view would remove APIs that work
	}
	mine := slices.DeleteFunc(slices.Clone(ingresses), func(i kubernetes.Ingress) bool { return i.Spec.IngressClassName != c.Class })
	c.publish(ctx, mine, services)
	wanted := translate(mine, services, c.Domain)
	if !everything && reflect.DeepEqual(wanted, c.applied) {
		return nil
	}
	c.applied = translate(mine, services, c.Domain) // what follows changes wanted
	if err := c.apply(ctx, wanted); err != nil {
		return err
	}
	if !everything {
		c.Logger.Info("the workspace follows the cluster", "ingresses", len(mine), "routes", len(wanted.routes))
	}
	err := c.giveCertificates(ctx, wanted)
	c.warn(ctx, mine, wanted.warnings)
	return err
}

// apply gives the plan to the workspace, without what the control plane refuses: the
// mistake of one Ingress does not stop the others.
func (c *Controller) apply(ctx context.Context, wanted *plan) error {
	current, err := c.read(ctx)
	if err != nil {
		return err
	}
	for {
		services, routes := current.merge(wanted)
		err := c.Admin.apply(ctx, services, routes)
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
		if _, planned := wanted.services[name]; planned && kind == string(config.KindService) {
			wanted.dropService(name, reason)
			removed = true
		}
	}
	return removed
}

// giveCertificates sends the certificates that changed, and removes the ones that no
// Ingress names any more.
func (c *Controller) giveCertificates(ctx context.Context, wanted *plan) error {
	given, err := c.Admin.certificates(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for source, users := range wanted.secrets {
		name := source.certificate()
		problem, err := c.giveCertificate(ctx, source, given[name])
		failures = append(failures, err)
		for _, ingress := range users {
			if problem != "" {
				wanted.warn(ingress, "The certificate of the secret %s is not used: %s.", source.name, problem)
			}
		}
		delete(given, name)
	}
	for name := range given {
		failures = append(failures, c.Admin.deleteCertificate(ctx, name))
	}
	return errors.Join(failures...)
}

// giveCertificate returns the problem that people must solve, or the error of a failure.
func (c *Controller) giveCertificate(ctx context.Context, source secret, fingerprint string) (string, error) {
	files, err := c.Kubernetes.SecretIn(ctx, source.namespace, source.name)
	if err != nil {
		return "", err
	}
	chain, key := files["tls.crt"], files["tls.key"]
	if len(chain) == 0 || len(key) == 0 {
		return "the secret does not exist, or has no tls.crt and tls.key", nil
	}
	parsed, err := certificates.Parse(string(chain))
	if err != nil {
		return err.Error(), nil
	}
	if parsed.Describe().Fingerprint == fingerprint {
		return "", nil
	}
	err = c.Admin.putCertificate(ctx, source.certificate(), chain, key)
	if problems := problemsOf(err); len(problems) > 0 {
		return problems[0].Message, nil
	}
	return "", err
}

// publish writes the address of the gateways in each Ingress.
func (c *Controller) publish(ctx context.Context, ingresses []kubernetes.Ingress, services []kubernetes.Service) {
	at := slices.IndexFunc(services, func(s kubernetes.Service) bool { return s.Key() == c.Published })
	if at < 0 {
		return
	}
	addresses := services[at].Status.LoadBalancer.Ingress
	if len(addresses) == 0 && services[at].Spec.Type != "LoadBalancer" {
		addresses = []kubernetes.Address{{IP: services[at].Spec.ClusterIP}}
	}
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

// state is what the workspace holds now.
type state struct {
	services, routes map[string]map[string]any
	// kept are the services and the routes to disable instead of removing them.
	kept struct{ services, routes map[string]bool }
	all  bool
}

func (c *Controller) read(ctx context.Context) (*state, error) {
	services, err := c.Admin.list(ctx, "services")
	if err != nil {
		return nil, err
	}
	routes, err := c.Admin.list(ctx, "routes")
	if err != nil {
		return nil, err
	}
	plugins, err := c.Admin.list(ctx, "plugins")
	if err != nil {
		return nil, err
	}
	s := &state{services: services, routes: routes}
	s.kept.services, s.kept.routes = map[string]bool{}, map[string]bool{}
	for _, plugin := range plugins {
		if name, _ := plugin["service"].(string); name != "" {
			s.kept.services[name] = true
		}
		if name, _ := plugin["route"].(string); name != "" {
			s.kept.routes[name] = true
		}
	}
	return s, nil
}

// keepAll disables everything instead of removing it, for what this controller does not
// understand. It tells whether that is new.
func (s *state) keepAll() bool {
	before := s.all
	s.all = true
	return !before
}

// merge returns the plan, with what has plugins and is not in the cluster any more. That is
// disabled, not removed: when it comes back, it is protected as before.
func (s *state) merge(wanted *plan) (services, routes []any) {
	needed := maps.Clone(s.kept.services)
	for _, name := range slices.Sorted(maps.Keys(wanted.routes)) {
		routes = append(routes, wanted.routes[name])
	}
	for name, former := range s.routes {
		if _, planned := wanted.routes[name]; planned || !s.all && !s.kept.routes[name] {
			continue
		}
		routes = append(routes, disabled(former))
		service, _ := former["service"].(string)
		needed[service] = true
	}
	for _, name := range slices.Sorted(maps.Keys(wanted.services)) {
		services = append(services, wanted.services[name])
	}
	for name, former := range s.services {
		if _, planned := wanted.services[name]; !planned && (s.all || needed[name]) {
			services = append(services, disabled(former))
		}
	}
	return services, routes
}

func disabled(document map[string]any) map[string]any {
	copied := maps.Clone(document)
	copied["enabled"] = false
	return copied
}
