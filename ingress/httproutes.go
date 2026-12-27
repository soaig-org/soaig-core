package ingress

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

const (
	// pluginPrefix tells the plugins of the controller from the ones of people.
	pluginPrefix = "gateway-api."
	// nowhere is the service of the routes that a plugin answers. It never exists.
	nowhere = "gateway-api"
	// maxWeight is the one of a target of an upstream.
	maxWeight = 100
)

var nowhereService = service{Name: nowhere, Enabled: true, Protocol: "http", Host: nowhere + ".invalid", Port: 80}

// httpRoute is an HTTPRoute that names a Gateway of the classes, with what its status says.
type httpRoute struct {
	kubernetes.HTTPRoute
	parents    []parent
	unresolved problem
}

type parent struct {
	ref     kubernetes.ParentReference
	refused problem
}

// candidate is a route of Soaig that waits for its priority.
type candidate struct {
	route
	// place is what the routes that compete have in common.
	place string
}

func ownerOf(kind string, m kubernetes.Meta) string { return kind + " " + m.Key() }

func (t *translator) httpRoute(found kubernetes.HTTPRoute) {
	r := &httpRoute{HTTPRoute: found}
	unsupported := unsupportedPart(found)
	served := hosts{}
	attached := map[*listener]bool{}
	for _, ref := range found.Spec.ParentRefs {
		g := t.parentOf(found, ref)
		if g == nil {
			continue
		}
		listeners, refused := t.attach(found, g, ref, served)
		if unsupported != "" && !refused.exists() {
			listeners, refused = nil, because("UnsupportedValue", "Soaig does not support %s: nothing of this route is served.", unsupported)
		}
		for _, l := range listeners {
			attached[l] = true
		}
		r.parents = append(r.parents, parent{ref, refused})
	}
	if len(r.parents) == 0 {
		return // it belongs to another controller
	}
	t.view.routes = append(t.view.routes, r)
	for l := range attached {
		l.attached++
	}
	if unsupported != "" {
		served = hosts{}
	}
	for _, rule := range found.Spec.Rules {
		t.rule(r, rule, served)
	}
}

// parentOf returns the Gateway of the classes that a route names, or nil.
func (t *translator) parentOf(route kubernetes.HTTPRoute, ref kubernetes.ParentReference) *gateway {
	if valueOr(ref.Group, kubernetes.GatewayGroup) != kubernetes.GatewayGroup || valueOr(ref.Kind, "Gateway") != "Gateway" {
		return nil
	}
	return t.view.gateways[valueOr(ref.Namespace, route.Namespace)+"/"+ref.Name]
}

// unsupportedPart names something of a route that Soaig cannot do. Serving the rest would
// do something else than what people wrote.
func unsupportedPart(route kubernetes.HTTPRoute) string {
	for _, rule := range route.Spec.Rules {
		if part := cmp.Or(unsupportedField(rule), unsupportedFilter(rule)); part != "" {
			return part
		}
		if slices.ContainsFunc(rule.Matches, isUnsupported) {
			return "regular expressions and query parameters in matches"
		}
	}
	return ""
}

func unsupportedField(rule kubernetes.HTTPRouteRule) string {
	switch {
	case rule.Timeouts != nil:
		return "timeouts"
	case rule.Retry != nil:
		return "retry"
	case rule.SessionPersistence != nil:
		return "sessionPersistence"
	case slices.ContainsFunc(rule.BackendRefs, func(b kubernetes.BackendReference) bool { return len(b.Filters) > 0 }):
		return "the filters of a backend"
	}
	return ""
}

func unsupportedFilter(rule kubernetes.HTTPRouteRule) string {
	for _, filter := range rule.Filters {
		if filter.Type != "RequestHeaderModifier" && filter.Type != "RequestRedirect" {
			return "the filter " + filter.Type
		}
		if filter.RequestRedirect.Path != nil {
			return "a redirect to another path"
		}
	}
	return ""
}

func isUnsupported(match kubernetes.HTTPRouteMatch) bool {
	for _, header := range match.Headers {
		if header.Type == "RegularExpression" {
			return true
		}
	}
	return len(match.QueryParams) > 0 || match.Path != nil && match.Path.Type == "RegularExpression"
}

// rule makes a route of Soaig for each host and each match. Their plugins and their service
// are the same.
func (t *translator) rule(r *httpRoute, rule kubernetes.HTTPRouteRule, served hosts) {
	target := t.target(r, rule)
	matches := rule.Matches
	if len(matches) == 0 {
		matches = []kubernetes.HTTPRouteMatch{{}}
	}
	for _, match := range matches {
		for _, host := range served.names() {
			created := matching(match, host)
			// The name follows what the route matches, not its position: a plugin of the route
			// never moves to another one.
			identity := strings.Join([]string{ownerOf("HTTPRoute", r.Meta), created.place, strings.Join(created.Methods, ""), describe(created.Headers)}, " ")
			created.Name = unique(r.Namespace+"."+r.Name, identity)
			if _, exists := t.owners[created.Name]; exists {
				continue // the first rule wins
			}
			if len(served[host]) == 1 {
				created.Schemes = served[host]
			}
			created.Service, created.PreserveHost = target.service, true
			t.owners[created.Name] = ownerOf("HTTPRoute", r.Meta)
			t.candidates = append(t.candidates, created)
			for name, config := range target.plugins {
				full := pluginPrefix + name + "." + created.Name
				full = shorten(full, full)
				t.plugins[full] = plugin{Name: full, Plugin: name, Route: created.Name, Config: config}
			}
		}
	}
}

func matching(match kubernetes.HTTPRouteMatch, host string) candidate {
	served := address{host: host, path: "/"}
	if match.Path != nil {
		served.path, served.pathType = match.Path.Value, match.Path.Type
	}
	served = served.normalize()
	created := candidate{route: route{Paths: []string{served.path}, PathType: served.pathType}, place: served.pathType + " " + served.String()}
	if host != "" {
		created.Hosts = []string{host}
	}
	if match.Method != "" {
		created.Methods = []string{match.Method}
	}
	for _, header := range match.Headers {
		name := strings.ToLower(header.Name)
		if _, exists := created.Headers[name]; exists {
			continue // the first one counts, says the specification
		}
		if created.Headers == nil {
			created.Headers = map[string][]string{}
		}
		created.Headers[name] = []string{header.Value}
	}
	return created
}

func describe(headers map[string][]string) string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		parts = append(parts, name+"="+strings.Join(headers[name], ","))
	}
	return strings.Join(parts, "&")
}

// rank gives their priority to the routes with the same host and path, in the order of the
// specification: a method, then the number of headers, then the age of the object and the
// order of its rules, which is the one of the candidates. The lowest is 1: a route of the
// Gateway API goes before an Ingress, which has none.
func (t *translator) rank() {
	places := map[string][]candidate{}
	for _, c := range t.candidates {
		places[c.place] = append(places[c.place], c)
	}
	for _, rivals := range places {
		slices.SortStableFunc(rivals, func(a, b candidate) int {
			return cmp.Or(cmp.Compare(len(b.Methods), len(a.Methods)), cmp.Compare(len(b.Headers), len(a.Headers)))
		})
		for i, c := range rivals {
			c.Priority = len(rivals) - i
			t.routes[c.Name] = c.route
		}
	}
}

// target is what answers the requests of a rule.
type target struct {
	service string
	plugins map[string]any
}

func (t *translator) target(r *httpRoute, rule kubernetes.HTTPRouteRule) target {
	plugins := map[string]any{}
	for _, filter := range rule.Filters {
		if filter.Type == "RequestRedirect" {
			return target{t.nowhere(), map[string]any{"redirect": redirection(filter)}}
		}
		plugins["request-transformer"] = headerChanges(filter)
	}
	service := t.balanced(r, rule.BackendRefs)
	if service == "" {
		return target{t.nowhere(), map[string]any{"mock": map[string]int{"status": 500}}}
	}
	return target{service, plugins}
}

func (t *translator) nowhere() string {
	t.services[nowhere] = nowhereService
	return nowhere
}

func redirection(filter kubernetes.HTTPRouteFilter) map[string]any {
	asked := filter.RequestRedirect
	config := map[string]any{"status": cmp.Or(asked.StatusCode, 302)}
	if asked.Scheme != "" {
		config["scheme"] = asked.Scheme
	}
	if asked.Hostname != "" {
		config["host"] = asked.Hostname
	}
	if asked.Port != 0 {
		config["port"] = asked.Port
	}
	return config
}

func headerChanges(filter kubernetes.HTTPRouteFilter) map[string]any {
	asked := filter.RequestHeaderModifier
	byName := func(headers []kubernetes.HTTPHeader) map[string]string {
		values := map[string]string{}
		for _, header := range headers {
			values[header.Name] = header.Value
		}
		return values
	}
	return map[string]any{"headers": map[string]any{
		"set": byName(asked.Set), "add": byName(asked.Add), "remove": append([]string{}, asked.Remove...),
	}}
}

// balanced returns the service that shares the requests between the backends of a rule, or
// nothing when none of them can work. One that cannot is left out: the others take its share.
func (t *translator) balanced(r *httpRoute, refs []kubernetes.BackendReference) string {
	var backends []service
	var weights []int
	for _, ref := range refs {
		found, p := t.backendOf(r, ref)
		if !p.exists() && len(backends) > 0 && found.Protocol != backends[0].Protocol {
			p = because("UnsupportedProtocol", "The backends of a rule must have the same protocol.")
		}
		if p.exists() {
			r.unresolved = p
			continue
		}
		if weight := valueOr(ref.Weight, 1); weight > 0 {
			backends, weights = append(backends, found), append(weights, weight)
		}
	}
	if len(backends) == 0 {
		return ""
	}
	if len(backends) == 1 {
		t.services[backends[0].Name] = backends[0]
		return backends[0].Name
	}
	return t.share(r, backends, weights)
}

// share spreads the requests on several services with an upstream.
func (t *translator) share(r *httpRoute, backends []service, weights []int) string {
	heaviest := slices.Max(weights)
	created := upstream{}
	identity := ownerOf("HTTPRoute", r.Meta)
	for i, backend := range backends {
		weight := weights[i]
		if heaviest > maxWeight {
			weight = max(1, weight*maxWeight/heaviest)
		}
		created.Targets = append(created.Targets, upstreamTarget{backend.Host, backend.Port, weight})
		identity += " " + backend.Name
	}
	created.Name = unique(r.Namespace+"."+r.Name, identity)
	t.upstreams[created.Name] = created
	shared := backends[0]
	shared.Name, shared.Upstream = created.Name, created.Name
	t.services[shared.Name] = shared
	return shared.Name
}

func (t *translator) backendOf(r *httpRoute, ref kubernetes.BackendReference) (service, problem) {
	namespace := valueOr(ref.Namespace, r.Namespace)
	if valueOr(ref.Group, "") != "" || valueOr(ref.Kind, "Service") != "Service" {
		return service{}, because("InvalidKind", "The backend %s is not a Service.", ref.Name)
	}
	if !t.granted("HTTPRoute", r.Namespace, "Service", namespace, ref.Name) {
		return service{}, because("RefNotPermitted", "No ReferenceGrant of the namespace %s allows the service %s.", namespace, ref.Name)
	}
	found, reason := t.backend(namespace, ref.Name, ref.Port, "")
	if reason != "" {
		return service{}, because("BackendNotFound", "The service %s %s.", ref.Name, reason)
	}
	return found, problem{}
}
