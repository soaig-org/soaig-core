// Package ingress brings a workspace to the state of the Ingress objects of a Kubernetes
// cluster, and of the ones of its Gateway API. It is a client of both: the control plane and
// the gateways do not know Kubernetes.
package ingress

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

const (
	maxNameLength = 128
	// certificatePrefix tells the certificates of the controller from the ones that
	// administrators give to the same workspace.
	certificatePrefix = "ingress."
	// foreignAnnotations belong to another controller, that people often come from.
	foreignAnnotations = "nginx.ingress.kubernetes.io/"
)

// service is a service of Soaig. What it leaves out has the default of the schema.
type service struct {
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Upstream string `json:"upstream,omitempty"`
}

// route is a route of Soaig.
type route struct {
	Name         string              `json:"name"`
	Enabled      *bool               `json:"enabled,omitempty"`
	Service      string              `json:"service"`
	Hosts        []string            `json:"hosts,omitempty"`
	Paths        []string            `json:"paths"`
	PathType     string              `json:"path_type"`
	Methods      []string            `json:"methods,omitempty"`
	Schemes      []string            `json:"schemes,omitempty"`
	Headers      map[string][]string `json:"headers,omitempty"`
	Priority     int                 `json:"priority"`
	StripPath    bool                `json:"strip_path"`
	PreserveHost bool                `json:"preserve_host"`
}

// upstream is an upstream of Soaig.
type upstream struct {
	Name    string           `json:"name"`
	Targets []upstreamTarget `json:"targets"`
}

type upstreamTarget struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Weight int    `json:"weight"`
}

// plugin is a plugin of one route.
type plugin struct {
	Name   string `json:"name"`
	Plugin string `json:"plugin"`
	Route  string `json:"route"`
	Config any    `json:"config"`
}

// secret names a certificate, and the object of Kubernetes that holds it.
type secret struct{ namespace, name string }

func (s secret) certificate() string {
	return shorten(certificatePrefix+s.namespace+"."+s.name, s.namespace+"/"+s.name)
}

// plan is what the workspace must hold.
type plan struct {
	upstreams map[string]upstream
	services  map[string]service
	routes    map[string]route
	plugins   map[string]plugin
	// owners gives the object of each route: "namespace/name" for an Ingress, with the kind
	// before it for the others.
	owners map[string]string
	// secrets gives the objects that use each one.
	secrets map[secret][]string
	// warnings are what people must know of their objects.
	warnings map[string][]string
	// unusable are the secrets that hold no certificate, with the reason.
	unusable map[secret]string
	// refused are the ones whose certificate the control plane does not use, with the reason.
	refused map[secret]string
}

func newPlan() plan {
	return plan{
		upstreams: map[string]upstream{}, services: map[string]service{}, routes: map[string]route{}, plugins: map[string]plugin{},
		owners: map[string]string{}, secrets: map[secret][]string{}, warnings: map[string][]string{}, unusable: map[secret]string{}, refused: map[secret]string{},
	}
}

func (p *plan) warn(owner, format string, values ...any) {
	message := fmt.Sprintf(format, values...)
	if !slices.Contains(p.warnings[owner], message) {
		p.warnings[owner] = append(p.warnings[owner], message)
	}
}

// cluster is what the controller follows. A list is nil until Kubernetes gave it.
type cluster struct {
	ingresses  []kubernetes.Ingress
	services   []kubernetes.Service
	classes    []kubernetes.GatewayClass
	gateways   []kubernetes.Gateway
	httpRoutes []kubernetes.HTTPRoute
	grants     []kubernetes.ReferenceGrant
	namespaces []kubernetes.Namespace
}

// view is what the status of the objects of the Gateway API says.
type view struct {
	classes  []kubernetes.GatewayClass
	gateways map[string]*gateway
	routes   []*httpRoute
}

// options are the ones of the controller that a translation needs.
type options struct {
	// class is the ingressClassName of the objects to serve, and gatewayController the
	// controllerName of the classes of the Gateway API. Empty, there is no Gateway API.
	class, gatewayController string
	// domain is the one of the cluster.
	domain string
	// ports are the ones on which the clients call the gateways, by scheme.
	ports map[string]int
}

// translator holds what a translation reads.
type translator struct {
	plan
	options
	cluster cluster
	view    view
	// known are the services of the cluster, by "namespace/name".
	known map[string]kubernetes.Service
	// taken gives the Ingress that serves a host and a path.
	taken map[string]string
	// labels are the ones of each namespace.
	labels map[string]map[string]string
	// candidates are the routes of the Gateway API, the strongest first in each object.
	candidates []candidate
}

// translate turns the objects of the controller into a plan, and into what to tell of them.
func translate(c cluster, o options) (*plan, *view) {
	t := &translator{
		plan: newPlan(), cluster: c, options: o, view: view{gateways: map[string]*gateway{}},
		known: map[string]kubernetes.Service{}, taken: map[string]string{}, labels: map[string]map[string]string{},
	}
	for _, found := range c.services {
		t.known[found.Key()] = found
	}
	for _, ingress := range c.served(o.class) {
		t.add(ingress)
	}
	if o.gatewayController != "" {
		t.addGateways()
	}
	return &t.plan, &t.view
}

// served returns the Ingress objects of a class. The oldest one keeps its traffic when a
// newer one asks for the same path.
func (c cluster) served(class string) []kubernetes.Ingress {
	mine := slices.DeleteFunc(slices.Clone(c.ingresses), func(i kubernetes.Ingress) bool { return i.Spec.IngressClassName != class })
	slices.SortFunc(mine, func(a, b kubernetes.Ingress) int {
		return cmp.Or(a.CreationTimestamp.Compare(b.CreationTimestamp), cmp.Compare(a.Key(), b.Key()))
	})
	return mine
}

func (t *translator) add(ingress kubernetes.Ingress) {
	key := ingress.Key()
	for _, tls := range ingress.Spec.TLS {
		if tls.SecretName != "" {
			wanted := secret{ingress.Namespace, tls.SecretName}
			t.secrets[wanted] = append(t.secrets[wanted], key)
		}
	}
	if ignored := foreign(ingress.Annotations); len(ignored) > 0 {
		t.warn(key, "Soaig ignores the annotations of ingress-nginx: %s. Use its plugins instead.", strings.Join(ignored, ", "))
	}
	for _, rule := range ingress.Spec.Rules {
		for _, path := range rule.HTTP.Paths {
			t.route(ingress.Meta, address{rule.Host, path.Path, path.PathType}, path.Backend)
		}
	}
	if ingress.Spec.DefaultBackend != nil {
		t.route(ingress.Meta, address{path: "/"}, *ingress.Spec.DefaultBackend)
	}
}

func foreign(annotations map[string]string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(annotations)) {
		if short, found := strings.CutPrefix(name, foreignAnnotations); found {
			names = append(names, short)
		}
	}
	return names
}

// address is what a path of an Ingress serves.
type address struct{ host, path, pathType string }

// normalize gives the same address to the paths that Soaig reads in the same way.
func (a address) normalize() address {
	if a.pathType == kubernetes.PathExact {
		return address{a.host, a.path, "exact"}
	}
	return address{a.host, "/" + strings.Trim(a.path, "/"), "prefix"}
}

func (a address) String() string { return a.host + a.path }

func (t *translator) route(owner kubernetes.Meta, asked address, backend kubernetes.IngressBackend) {
	served := asked.normalize()
	identity := served.pathType + " " + served.String()
	if first, taken := t.taken[identity]; taken {
		if first != owner.Key() {
			t.warn(owner.Key(), "%s is already served by the Ingress %s.", served, first)
		}
		return
	}
	if backend.Service == nil {
		t.warn(owner.Key(), "%s has no service: Soaig does not know the other backends.", served)
		return
	}
	t.taken[identity] = owner.Key()
	// The name follows the address, not the position of the rule: a plugin of the route
	// never moves to another one.
	name := unique(owner.Namespace+"."+owner.Name, owner.Key()+" "+identity)
	created := route{
		Name: name, Service: t.ingressService(owner, backend), Paths: []string{served.path}, PathType: served.pathType, PreserveHost: true,
	}
	if served.host != "" {
		created.Hosts = []string{served.host}
	}
	t.routes[name], t.owners[name] = created, owner.Key()
}

// ingressService adds the service of a backend, and returns its name. One that cannot work is
// disabled: its routes answer 503, and their requests do not reach a shorter path.
func (t *translator) ingressService(owner kubernetes.Meta, backend kubernetes.IngressBackend) string {
	asked := backend.Service
	created, reason := t.backend(owner.Namespace, asked.Name, asked.Port.Number, asked.Port.Name)
	if reason != "" {
		t.warn(owner.Key(), "The service %s %s: its paths answer 503.", asked.Name, reason)
	}
	t.services[created.Name] = created
	return created.Name
}

// backend describes the service of Soaig for a port of a Kubernetes service. When it cannot
// work, it is disabled and comes with the reason.
func (t *translator) backend(namespace, name string, number int, portName string) (service, string) {
	port := cmp.Or(portName, strconv.Itoa(number))
	full := namespace + "." + name + "." + port
	created := service{
		Name: shorten(full, full), Protocol: "http",
		Host: name + "." + namespace + ".svc." + t.domain, Port: cmp.Or(number, 80),
	}
	found, exists := t.known[namespace+"/"+name]
	at := slices.IndexFunc(found.Spec.Ports, func(p kubernetes.ServicePort) bool {
		return portName != "" && p.Name == portName || p.Port == number
	})
	switch {
	case !exists:
		return created, "does not exist"
	case found.Spec.Type == "ExternalName":
		return created, "is an ExternalName, which could lead anywhere"
	case at < 0:
		return created, "has no port " + port
	}
	called := calledPort(found, found.Spec.Ports[at])
	if called == 0 {
		return created, "is headless and gives a name to the port of its pods: Soaig needs its number"
	}
	created.Enabled, created.Port, created.Protocol = true, called, protocol(found.Spec.Ports[at].AppProtocol)
	return created, ""
}

// calledPort is the one that answers at the name of a service. Without an address of its own,
// this name leads to the pods, which have their own port. It is 0 when only its name is known.
func calledPort(found kubernetes.Service, port kubernetes.ServicePort) int {
	if found.Spec.ClusterIP != "None" || port.TargetPort == nil {
		return port.Port
	}
	number, _ := port.TargetPort.(float64)
	return int(number)
}

func protocol(name string) string {
	switch strings.ToLower(name) {
	case "https", "kubernetes.io/wss":
		return "https"
	case "grpc", "kubernetes.io/h2c":
		return "grpc"
	default:
		return "http"
	}
}

// unique ends a name with a short hash of identity.
func unique(name, identity string) string {
	hash := fmt.Sprintf("-%x", sha256.Sum256([]byte(identity)))[:9]
	return name[:min(len(name), maxNameLength-len(hash))] + hash
}

// shorten only changes the names that Soaig finds too long.
func shorten(name, identity string) string {
	if len(name) <= maxNameLength {
		return name
	}
	return unique(name, identity)
}

// drop removes a route that the control plane refuses, and tells its owner why. An HTTPRoute
// goes with everything it asks for: its status speaks of the whole object.
func (p *plan) drop(name, reason string) {
	owner, dropped := p.owners[name], p.routes[name]
	p.warn(owner, "%s is not served: %s.", address{strings.Join(dropped.Hosts, ""), dropped.Paths[0], ""}, reason)
	for other, r := range p.routes {
		if r.Name == name || strings.Contains(owner, " ") && p.owners[other] == owner {
			delete(p.routes, other)
			maps.DeleteFunc(p.plugins, func(_ string, own plugin) bool { return own.Route == other })
		}
	}
}

// dropService removes a service that the control plane refuses, with its routes.
func (p *plan) dropService(name, reason string) {
	for _, r := range slices.Collect(maps.Values(p.routes)) {
		if _, exists := p.routes[r.Name]; exists && r.Service == name {
			p.drop(r.Name, reason)
		}
	}
	delete(p.services, name)
}
