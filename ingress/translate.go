// Package ingress brings a workspace to the state of the Ingress objects of a
// Kubernetes cluster. It is a client of both: the control plane and the gateways
// do not know Kubernetes.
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
}

// route is a route of Soaig.
type route struct {
	Name         string   `json:"name"`
	Service      string   `json:"service"`
	Hosts        []string `json:"hosts,omitempty"`
	Paths        []string `json:"paths"`
	PathType     string   `json:"path_type"`
	StripPath    bool     `json:"strip_path"`
	PreserveHost bool     `json:"preserve_host"`
}

// secret names a certificate, and the object of Kubernetes that holds it.
type secret struct{ namespace, name string }

func (s secret) certificate() string {
	return shorten(certificatePrefix+s.namespace+"."+s.name, s.namespace+"/"+s.name)
}

// plan is what the workspace must hold.
type plan struct {
	services map[string]service
	routes   map[string]route
	// owners gives the Ingress of each route, by "namespace/name".
	owners map[string]string
	// secrets gives the Ingress objects that use each one.
	secrets map[secret][]string
	// warnings are what people must know of their Ingress.
	warnings map[string][]string
}

func (p *plan) warn(ingress, format string, values ...any) {
	message := fmt.Sprintf(format, values...)
	if !slices.Contains(p.warnings[ingress], message) {
		p.warnings[ingress] = append(p.warnings[ingress], message)
	}
}

// translator holds what a translation reads.
type translator struct {
	plan
	domain string
	// services are the ones of the cluster, by "namespace/name".
	services map[string]kubernetes.Service
	// taken gives the Ingress that serves a host and a path.
	taken map[string]string
}

// translate turns the Ingress objects of the controller into a plan. domain is the one of
// the cluster.
func translate(ingresses []kubernetes.Ingress, services []kubernetes.Service, domain string) *plan {
	t := &translator{
		plan: plan{
			services: map[string]service{}, routes: map[string]route{}, owners: map[string]string{},
			secrets: map[secret][]string{}, warnings: map[string][]string{},
		},
		domain: domain, services: map[string]kubernetes.Service{}, taken: map[string]string{},
	}
	for _, found := range services {
		t.services[found.Key()] = found
	}
	// The oldest object keeps its traffic when a newer one asks for the same path.
	slices.SortFunc(ingresses, func(a, b kubernetes.Ingress) int {
		return cmp.Or(a.CreationTimestamp.Compare(b.CreationTimestamp), cmp.Compare(a.Key(), b.Key()))
	})
	for _, ingress := range ingresses {
		t.add(ingress)
	}
	return &t.plan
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
		Name: name, Service: t.service(owner, backend), Paths: []string{served.path}, PathType: served.pathType, PreserveHost: true,
	}
	if served.host != "" {
		created.Hosts = []string{served.host}
	}
	t.routes[name], t.owners[name] = created, owner.Key()
}

// service adds the service of a backend, and returns its name. One that cannot work is
// disabled: its routes answer 503, and their requests do not reach a shorter path.
func (t *translator) service(owner kubernetes.Meta, backend kubernetes.IngressBackend) string {
	asked := backend.Service
	port := cmp.Or(asked.Port.Name, strconv.Itoa(asked.Port.Number))
	full := owner.Namespace + "." + asked.Name + "." + port
	created := service{
		Name: shorten(full, full), Protocol: "http",
		Host: asked.Name + "." + owner.Namespace + ".svc." + t.domain, Port: cmp.Or(asked.Port.Number, 80),
	}
	found, exists := t.services[owner.Namespace+"/"+asked.Name]
	at := slices.IndexFunc(found.Spec.Ports, func(p kubernetes.ServicePort) bool {
		return asked.Port.Name != "" && p.Name == asked.Port.Name || p.Port == asked.Port.Number
	})
	switch {
	case !exists:
		t.warn(owner.Key(), "The service %s does not exist: its paths answer 503.", asked.Name)
	case found.Spec.Type == "ExternalName":
		t.warn(owner.Key(), "The service %s is an ExternalName, which could lead anywhere: its paths answer 503.", asked.Name)
	case at < 0:
		t.warn(owner.Key(), "The service %s has no port %s: its paths answer 503.", asked.Name, port)
	default:
		created.Enabled, created.Port = true, found.Spec.Ports[at].Port
		created.Protocol = protocol(found.Spec.Ports[at].AppProtocol)
	}
	t.plan.services[created.Name] = created
	return created.Name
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

// drop removes a route that the control plane refuses, and tells its Ingress why.
func (p *plan) drop(name, reason string) {
	p.warn(p.owners[name], "%s is not served: %s.", address{strings.Join(p.routes[name].Hosts, ""), p.routes[name].Paths[0], ""}, reason)
	delete(p.routes, name)
}

// dropService removes a service that the control plane refuses, with its routes.
func (p *plan) dropService(name, reason string) {
	for _, r := range slices.Collect(maps.Values(p.routes)) {
		if r.Service == name {
			p.drop(r.Name, reason)
		}
	}
	delete(p.services, name)
}
