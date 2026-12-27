package ingress

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

// Conditions of the Gateway API, with what they say when everything is right.
const (
	accepted     = "Accepted"
	programmed   = "Programmed"
	resolvedRefs = "ResolvedRefs"
	conflicted   = "Conflicted"
)

// problem is the reason of a condition that is not met, empty when it is.
type problem struct{ reason, message string }

func (p problem) exists() bool { return p.reason != "" }

func because(reason, format string, values ...any) problem {
	return problem{reason, fmt.Sprintf(format, values...)}
}

// gateway is a Gateway of the classes, with what its status says.
type gateway struct {
	kubernetes.Gateway
	refused   problem
	listeners []*listener
}

type listener struct {
	kubernetes.Listener
	refused, unresolved problem
	// kinds are the ones that people allow and Soaig knows.
	kinds []kubernetes.RouteKind
	// secrets hold the certificates that the listener may use.
	secrets  []secret
	attached int
}

func (l *listener) scheme() string { return strings.ToLower(l.Protocol) }

// allows tells whether the routes of a namespace may use the listener.
func (l *listener) allows(own, namespace string, labels map[string]string) bool {
	if len(l.kinds) == 0 {
		return false
	}
	switch l.AllowedRoutes.Namespaces.From {
	case "All":
		return true
	case "Selector":
		return l.AllowedRoutes.Namespaces.Selector.Matches(labels)
	default:
		return own == namespace
	}
}

// addGateways reads the Gateways of the classes, then the routes that ask for them.
func (t *translator) addGateways() {
	served := map[string]bool{}
	for _, class := range t.cluster.classes {
		if class.Spec.ControllerName == t.gatewayController {
			t.view.classes = append(t.view.classes, class)
			served[class.Name] = !classProblem(class).exists()
		}
	}
	for _, found := range t.cluster.gateways {
		if served[found.Spec.GatewayClassName] {
			t.view.gateways[found.Key()] = t.gateway(found)
		}
	}
	for _, namespace := range t.cluster.namespaces {
		t.labels[namespace.Name] = namespace.Labels
	}
	// The oldest route goes first when nothing else tells two routes apart.
	routes := slices.SortedFunc(slices.Values(t.cluster.httpRoutes), func(a, b kubernetes.HTTPRoute) int {
		return cmp.Or(a.CreationTimestamp.Compare(b.CreationTimestamp), cmp.Compare(a.Key(), b.Key()))
	})
	for _, route := range routes {
		t.httpRoute(route)
	}
	t.rank()
}

// classProblem tells why Soaig does not serve a class that names it.
func classProblem(class kubernetes.GatewayClass) problem {
	if class.Spec.ParametersRef != nil {
		return because("InvalidParameters", "Soaig has no parameters: remove parametersRef.")
	}
	return problem{}
}

func (t *translator) gateway(found kubernetes.Gateway) *gateway {
	g := &gateway{Gateway: found}
	switch {
	case len(found.Spec.Addresses) > 0:
		g.refused = because("UnsupportedAddress", "The address is the one of the service of the gateways: remove addresses.")
	case found.Spec.TLS != nil:
		g.refused = because("Invalid", "Soaig does not support the field tls of a Gateway. The one of a listener holds its certificates.")
	case found.Spec.Infrastructure.ParametersRef != nil:
		g.refused = because("InvalidParameters", "Soaig has no parameters: remove parametersRef.")
	}
	for _, spec := range found.Spec.Listeners {
		l := &listener{Listener: spec, refused: g.refused}
		if !g.refused.exists() {
			t.listen(g, l)
		}
		g.listeners = append(g.listeners, l)
	}
	if !g.refused.exists() && !slices.ContainsFunc(g.listeners, func(l *listener) bool { return !l.refused.exists() }) {
		g.refused = because("ListenersNotValid", "No listener can be used.")
	}
	return g
}

// listen checks what a listener asks for.
func (t *translator) listen(g *gateway, l *listener) {
	port, supported := t.ports[l.scheme()]
	switch {
	case !supported || l.Protocol != strings.ToUpper(l.Protocol):
		l.refused = because("UnsupportedProtocol", "The protocol must be HTTP or HTTPS.")
		return
	case l.Port != port:
		l.refused = because("PortUnavailable", "The gateways serve %s on the port %d.", l.Protocol, port)
		return
	case l.TLS.Mode == "Passthrough":
		l.refused = because("UnsupportedProtocol", "The gateways end TLS: the mode Passthrough is not supported.")
		return
	}
	l.kinds, l.unresolved = routeKinds(l.AllowedRoutes.Kinds)
	if l.scheme() != "https" {
		return
	}
	for _, reference := range l.TLS.CertificateRefs {
		wanted, p := t.certificateOf(g, reference)
		if p.exists() {
			l.unresolved = p
			continue
		}
		l.secrets = append(l.secrets, wanted)
		t.secrets[wanted] = append(t.secrets[wanted], ownerOf("Gateway", g.Meta))
	}
	if len(l.TLS.CertificateRefs) == 0 {
		l.unresolved = because("InvalidCertificateRef", "An HTTPS listener needs a certificate.")
	}
}

// routeKinds keeps the kinds that Soaig serves, all of them when the listener names none.
func routeKinds(asked []kubernetes.RouteKind) ([]kubernetes.RouteKind, problem) {
	group := kubernetes.GatewayGroup
	served := []kubernetes.RouteKind{{Group: &group, Kind: "HTTPRoute"}}
	if len(asked) == 0 {
		return served, problem{}
	}
	kinds, p := []kubernetes.RouteKind{}, problem{}
	for _, kind := range asked {
		if kind.Kind == "HTTPRoute" && valueOr(kind.Group, group) == group {
			kinds = served
			continue
		}
		p = because("InvalidRouteKinds", "Soaig does not serve the kind %s.", kind.Kind)
	}
	return kinds, p
}

func valueOr[T any](value *T, missing T) T {
	if value == nil {
		return missing
	}
	return *value
}

func (t *translator) certificateOf(g *gateway, r kubernetes.Reference) (secret, problem) {
	wanted := secret{valueOr(r.Namespace, g.Namespace), r.Name}
	switch {
	case valueOr(r.Group, "") != "" || valueOr(r.Kind, "Secret") != "Secret":
		return wanted, because("InvalidCertificateRef", "A certificate must be in a Secret.")
	case !t.granted("Gateway", g.Namespace, "Secret", wanted.namespace, wanted.name):
		return wanted, because("RefNotPermitted", "No ReferenceGrant of the namespace %s allows the secret %s.", wanted.namespace, wanted.name)
	}
	return wanted, problem{}
}

// granted tells whether an object may name another one, of its namespace or not.
func (t *translator) granted(fromKind, from, kind, namespace, name string) bool {
	if from == namespace {
		return true
	}
	return slices.ContainsFunc(t.cluster.grants, func(grant kubernetes.ReferenceGrant) bool {
		return grant.Namespace == namespace && gives(grant, fromKind, from, kind, name)
	})
}

func gives(grant kubernetes.ReferenceGrant, fromKind, from, kind, name string) bool {
	asked := false
	for _, f := range grant.Spec.From {
		asked = asked || f.Group == kubernetes.GatewayGroup && f.Kind == fromKind && f.Namespace == from
	}
	given := false
	for _, to := range grant.Spec.To {
		given = given || to.Group == "" && to.Kind == kind && (to.Name == "" || to.Name == name)
	}
	return asked && given
}

// attach finds the hosts of a route on the listeners of a parent, with their schemes.
func (t *translator) attach(route kubernetes.HTTPRoute, g *gateway, parent kubernetes.ParentReference, served hosts) ([]*listener, problem) {
	p := because("NoMatchingParent", "The Gateway has no such listener.")
	var found []*listener
	for _, l := range g.listeners {
		if l.refused.exists() || valueOr(parent.SectionName, l.Name) != l.Name || valueOr(parent.Port, l.Port) != l.Port {
			continue
		}
		if !l.allows(g.Namespace, route.Namespace, t.labels[route.Namespace]) {
			if p.reason == "NoMatchingParent" {
				p = because("NotAllowedByListeners", "The Gateway does not allow the routes of this namespace.")
			}
			continue
		}
		common := commonHosts(l.Hostname, route.Spec.Hostnames)
		if len(common) == 0 {
			p = because("NoMatchingListenerHostname", "No listener serves the hosts of the route.")
			continue
		}
		found = append(found, l)
		for _, host := range common {
			served.add(host, l.scheme())
		}
	}
	if len(found) > 0 {
		return found, problem{}
	}
	return nil, p
}

// hosts gives the schemes of each host. The empty one stands for every host.
type hosts map[string][]string

func (h hosts) add(host, scheme string) {
	if !slices.Contains(h[host], scheme) {
		h[host] = append(h[host], scheme)
		slices.Sort(h[host])
	}
}

func (h hosts) names() []string { return slices.Sorted(maps.Keys(h)) }

// commonHosts returns the hosts that a listener and a route both serve.
func commonHosts(listener string, route []string) []string {
	if len(route) == 0 {
		return []string{listener}
	}
	var common []string
	for _, host := range route {
		switch {
		case listener == "" || covers(listener, host):
			common = append(common, host)
		case covers(host, listener):
			common = append(common, listener)
		}
	}
	return common
}

// covers tells whether a host, such as *.example.com, holds another one.
func covers(host, other string) bool {
	domain, wildcard := strings.CutPrefix(host, "*")
	return host == other || wildcard && strings.HasSuffix(strings.TrimPrefix(other, "*"), domain)
}
