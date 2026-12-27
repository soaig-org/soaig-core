package ingress

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

const controllerName = "soaig.org/soaig"

// infrastructure is what most tests need: a class, the namespaces and a Gateway of shop.
const infrastructure = `
kind: GatewayClass
metadata: {name: soaig, generation: 1}
spec: {controllerName: soaig.org/soaig}
---
kind: Namespace
metadata: {name: shop, labels: {team: sales}}
---
kind: Namespace
metadata: {name: bank, labels: {team: money}}
---
kind: Gateway
metadata: {namespace: shop, name: main, generation: 1}
spec:
  gatewayClassName: soaig
  listeners:
  - {name: web, port: 80, protocol: HTTP}
---`

const published = `
kind: Service
metadata: {namespace: soaig, name: gateway}
spec: {type: ClusterIP, clusterIP: 10.0.0.9, ports: [{name: http, port: 80}, {name: https, port: 443}]}
---
kind: Service
metadata: {namespace: shop, name: orders}
spec: {type: ClusterIP, clusterIP: 10.0.0.1, ports: [{port: 8080}, {port: 8081}, {port: 9000, appProtocol: kubernetes.io/h2c}]}
---
kind: Service
metadata: {namespace: shop, name: pods}
spec: {type: ClusterIP, clusterIP: None, ports: [{port: 80, targetPort: 3000}, {port: 81, targetPort: web}, {port: 82}]}
---
kind: Service
metadata: {namespace: bank, name: accounts}
spec: {type: ClusterIP, clusterIP: 10.0.0.2, ports: [{port: 8080}]}
---`

// clusterOf reads manifests in YAML.
func clusterOf(t *testing.T, manifests string) cluster {
	t.Helper()
	c := cluster{
		ingresses: []kubernetes.Ingress{}, services: []kubernetes.Service{}, classes: []kubernetes.GatewayClass{}, gateways: []kubernetes.Gateway{},
		httpRoutes: []kubernetes.HTTPRoute{}, grants: []kubernetes.ReferenceGrant{}, namespaces: []kubernetes.Namespace{},
	}
	for manifest := range strings.SplitSeq(manifests, "\n---") {
		var object map[string]any
		if err := yaml.Unmarshal([]byte(manifest), &object); err != nil {
			t.Fatalf("%v in %s", err, manifest)
		}
		content, _ := json.Marshal(object)
		switch document := string(content); object["kind"] {
		case nil:
		case "Service":
			c.services = append(c.services, parse[kubernetes.Service](t, document))
		case "GatewayClass":
			c.classes = append(c.classes, parse[kubernetes.GatewayClass](t, document))
		case "Gateway":
			c.gateways = append(c.gateways, parse[kubernetes.Gateway](t, document))
		case "HTTPRoute":
			c.httpRoutes = append(c.httpRoutes, parse[kubernetes.HTTPRoute](t, document))
		case "ReferenceGrant":
			c.grants = append(c.grants, parse[kubernetes.ReferenceGrant](t, document))
		case "Namespace":
			c.namespaces = append(c.namespaces, parse[kubernetes.Namespace](t, document))
		default:
			t.Fatalf("unknown kind in %s", manifest)
		}
	}
	return c
}

func translateGateways(t *testing.T, manifests string) (*plan, *view) {
	t.Helper()
	return translate(clusterOf(t, published+manifests), options{
		class: "soaig", gatewayController: controllerName, domain: "cluster.local", ports: map[string]int{"http": 80, "https": 443},
	})
}

// httpRouteOf writes the manifest of an HTTPRoute of the Gateway main.
func httpRouteOf(name, spec string) string {
	return fmt.Sprintf(`
kind: HTTPRoute
metadata: {namespace: shop, name: %s, generation: 1}
spec:
  parentRefs: [{name: main}]
%s
---`, name, spec)
}

// answers gives, for each thing that a plan matches, "service" and the plugins of its route.
// The strongest routes come first in their place.
func answers(p *plan) map[string]string {
	found := map[string]string{}
	for _, r := range p.routes {
		parts := append([]string{strings.Join(r.Hosts, ",") + r.Paths[0], r.PathType}, r.Methods...)
		if len(r.Headers) > 0 {
			parts = append(parts, describe(r.Headers))
		}
		parts = append(append(parts, r.Schemes...), fmt.Sprint(r.Priority))
		answer := []string{r.Service}
		for _, name := range slices.Sorted(maps.Keys(p.plugins)) {
			if own := p.plugins[name]; own.Route == r.Name {
				config, _ := json.Marshal(own.Config)
				answer = append(answer, own.Plugin+" "+string(config))
			}
		}
		found[strings.Join(parts, " ")] = strings.Join(answer, " ")
	}
	return found
}

func wantAnswers(t *testing.T, name string, p *plan, want map[string]string) {
	t.Helper()
	got := answers(p)
	if maps.Equal(got, want) {
		return
	}
	t.Errorf("%s: got", name)
	for _, key := range slices.Sorted(maps.Keys(got)) {
		t.Errorf("  %q: %q", key, got[key])
	}
}

func TestHTTPRoutes(t *testing.T) {
	const web = "shop.orders.8080"
	for name, test := range map[string]struct {
		spec string
		want map[string]string
	}{
		"everything": {
			`  rules: [{backendRefs: [{name: orders, port: 8080}]}]`,
			map[string]string{"/ prefix http 1": web},
		},
		"each host and each match": {`
  hostnames: [a.test, "*.b.test"]
  rules:
  - matches: [{path: {type: Exact, value: /x}}, {path: {type: PathPrefix, value: /y/}}]
    backendRefs: [{name: orders, port: 8080}]`,
			map[string]string{
				"a.test/x exact http 1": web, "a.test/y prefix http 1": web, "*.b.test/x exact http 1": web, "*.b.test/y prefix http 1": web,
			},
		},
		"the order of the specification": {`
  rules:
  - {backendRefs: [{name: orders, port: 8080}]}
  - {matches: [{headers: [{name: A, value: "1"}]}], backendRefs: [{name: orders, port: 8080}]}
  - {matches: [{headers: [{name: B, value: "1"}, {name: b, value: "2"}, {name: a, value: "1"}]}], backendRefs: [{name: orders, port: 8080}]}
  - {matches: [{method: POST}], backendRefs: [{name: orders, port: 8080}]}
  - {matches: [{method: POST}], backendRefs: [{name: pods, port: 80}]}`,
			map[string]string{
				"/ prefix POST http 4": web, "/ prefix a=1&b=1 http 3": web, "/ prefix a=1 http 2": web, "/ prefix http 1": web,
			},
		},
		"headers of the request": {`
  rules:
  - filters: [{type: RequestHeaderModifier, requestHeaderModifier: {set: [{name: X-A, value: a}], add: [{name: X-B, value: b}], remove: [X-C]}}]
    backendRefs: [{name: orders, port: 8080}]`,
			map[string]string{"/ prefix http 1": web + ` request-transformer {"headers":{"add":{"X-B":"b"},"remove":["X-C"],"set":{"X-A":"a"}}}`},
		},
		"redirections": {`
  rules:
  - {filters: [{type: RequestRedirect, requestRedirect: {scheme: https}}]}
  - {matches: [{path: {type: Exact, value: /x}}], filters: [{type: RequestRedirect, requestRedirect: {hostname: b.test, port: 8443, statusCode: 301}}]}`,
			map[string]string{
				"/ prefix http 1": `gateway-api redirect {"scheme":"https","status":302}`,
				"/x exact http 1": `gateway-api redirect {"host":"b.test","port":8443,"status":301}`,
			},
		},
		"no backend": {
			`  rules: [{matches: [{path: {type: PathPrefix, value: /}}]}]`,
			map[string]string{"/ prefix http 1": `gateway-api mock {"status":500}`},
		},
		"ports of the pods": {`
  rules:
  - {matches: [{path: {type: Exact, value: /number}}], backendRefs: [{name: pods, port: 80}]}
  - {matches: [{path: {type: Exact, value: /same}}], backendRefs: [{name: pods, port: 82}]}`,
			map[string]string{"/number exact http 1": "shop.pods.80", "/same exact http 1": "shop.pods.82"},
		},
		"a backend without any share": {
			`  rules: [{backendRefs: [{name: orders, port: 8081, weight: 0}, {name: orders, port: 8080, weight: 1}]}]`,
			map[string]string{"/ prefix http 1": web},
		},
	} {
		p, seen := translateGateways(t, infrastructure+httpRouteOf("r", test.spec))
		wantAnswers(t, name, p, test.want)
		if r := seen.routes[0]; r.unresolved.exists() || r.parents[0].refused.exists() {
			t.Errorf("%s: got %v", name, r)
		}
	}
	p, _ := translateGateways(t, infrastructure+httpRouteOf("r", `  rules: [{backendRefs: [{name: pods, port: 80}]}]`))
	if got := p.services["shop.pods.80"].Port; got != 3000 {
		t.Errorf("got the port %d", got)
	}
}

func TestWeights(t *testing.T) {
	for refs, want := range map[string]string{
		"{name: orders, port: 8080, weight: 3}, {name: orders, port: 8081}":                 "[{orders.shop.svc.cluster.local 8080 3} {orders.shop.svc.cluster.local 8081 1}]",
		"{name: orders, port: 8080, weight: 900000}, {name: orders, port: 8081, weight: 9}": "[{orders.shop.svc.cluster.local 8080 100} {orders.shop.svc.cluster.local 8081 1}]",
	} {
		p, _ := translateGateways(t, infrastructure+httpRouteOf("r", "  rules: [{backendRefs: ["+refs+"]}]"))
		if len(p.upstreams) != 1 || len(p.services) != 1 || len(p.routes) != 1 {
			t.Fatalf("got %v", p)
		}
		for name, u := range p.upstreams {
			if got := fmt.Sprint(u.Targets); got != want || p.services[name].Upstream != name {
				t.Errorf("got %s", got)
			}
		}
	}
}

// A backend that cannot work is told, and the others answer.
func TestUnresolvedBackends(t *testing.T) {
	const grant = `
kind: ReferenceGrant
metadata: {namespace: bank, name: x}
spec: {from: [{group: gateway.networking.k8s.io, kind: HTTPRoute, namespace: %s}], to: [{group: "", kind: Service, name: %s}]}
---`
	for _, test := range []struct{ refs, grant, reason, service string }{
		{"{name: missing, port: 1}", "", "BackendNotFound", "gateway-api"},
		{"{name: orders, port: 1}", "", "BackendNotFound", "gateway-api"},
		{"{name: pods, port: 81}", "", "BackendNotFound", "gateway-api"},
		{"{name: orders, kind: Bucket, port: 1}", "", "InvalidKind", "gateway-api"},
		{"{name: orders, group: x.test, port: 1}", "", "InvalidKind", "gateway-api"},
		{"{name: missing, port: 1}, {name: orders, port: 8080}", "", "BackendNotFound", "shop.orders.8080"},
		{"{name: orders, port: 8080}, {name: orders, port: 9000}", "", "UnsupportedProtocol", "shop.orders.8080"},
		{"{name: accounts, namespace: bank, port: 8080}", "", "RefNotPermitted", "gateway-api"},
		{"{name: accounts, namespace: bank, port: 8080}", fmt.Sprintf(grant, "other", "accounts"), "RefNotPermitted", "gateway-api"},
		{"{name: accounts, namespace: bank, port: 8080}", fmt.Sprintf(grant, "shop", "other"), "RefNotPermitted", "gateway-api"},
		{"{name: accounts, namespace: bank, port: 8080}", fmt.Sprintf(grant, "shop", "accounts"), "", "bank.accounts.8080"},
		{"{name: accounts, namespace: bank, port: 8080}", fmt.Sprintf(grant, "shop", `""`), "", "bank.accounts.8080"},
	} {
		p, seen := translateGateways(t, infrastructure+test.grant+httpRouteOf("r", "  rules: [{backendRefs: ["+test.refs+"]}]"))
		if got := seen.routes[0].unresolved.reason; got != test.reason {
			t.Errorf("%s: got %q", test.refs, got)
		}
		for _, r := range p.routes {
			if r.Service != test.service {
				t.Errorf("%s: got %s", test.refs, r.Service)
			}
		}
	}
}

// Serving a part of a route would do something else than what people wrote.
func TestUnsupportedRoutes(t *testing.T) {
	for _, test := range []struct{ part, rule string }{
		{"timeouts", `timeouts: {request: 1s}`},
		{"retry", `retry: {attempts: 1}`},
		{"sessionPersistence", `sessionPersistence: {sessionName: x}`},
		{"the filters of a backend", `backendRefs: [{name: orders, port: 8080, filters: [{type: URLRewrite}]}]`},
		{"the filter URLRewrite", `filters: [{type: URLRewrite}]`},
		{"a redirect to another", `filters: [{type: RequestRedirect, requestRedirect: {path: {type: ReplaceFullPath}}}]`},
		{"regular expressions", `matches: [{path: {type: RegularExpression, value: /x}}]`},
		{"regular expressions", `matches: [{headers: [{type: RegularExpression, name: x, value: x}]}]`},
		{"query parameters", `matches: [{queryParams: [{name: x, value: x}]}]`},
	} {
		p, seen := translateGateways(t, infrastructure+httpRouteOf("r", "  rules: [{backendRefs: [{name: orders, port: 8080}]}, {"+test.rule+"}]"))
		refused := seen.routes[0].parents[0].refused
		if len(p.routes) > 0 || refused.reason != "UnsupportedValue" || !strings.Contains(refused.message, test.part) {
			t.Errorf("%s: got %v, %v", test.part, refused, answers(p))
		}
		if got := seen.gateways["shop/main"].listeners[0].attached; got != 0 {
			t.Errorf("%s: %d routes on the listener", test.part, got)
		}
	}
}

// The listeners decide which routes they serve, and for which hosts.
func TestAttachment(t *testing.T) {
	const gateways = `
kind: Gateway
metadata: {namespace: shop, name: open}
spec:
  gatewayClassName: soaig
  listeners:
  - {name: plain, port: 80, protocol: HTTP, hostname: "*.a.test", allowedRoutes: {namespaces: {from: All}}}
  - {name: secure, port: 443, protocol: HTTPS, hostname: x.a.test, tls: {certificateRefs: [{name: cert}]}, allowedRoutes: {namespaces: {from: All}}}
  - {name: sales, port: 80, protocol: HTTP, hostname: b.test, allowedRoutes: {namespaces: {from: Selector, selector: {matchLabels: {team: sales}}}}}
  - {name: rpc, port: 80, protocol: HTTP, hostname: rpc.test, allowedRoutes: {kinds: [{kind: GRPCRoute}]}}
---`
	for name, test := range map[string]struct{ namespace, parent, hostnames, reason, want string }{
		"every host":             {"bank", "", "", "", "*.a.test/ http, x.a.test/ https"},
		"both schemes":           {"bank", "", "x.a.test", "", "x.a.test/"},
		"under a wildcard":       {"bank", "", `"*.y.a.test", c.test`, "", "*.y.a.test/ http"},
		"a wildcard on a host":   {"bank", ", sectionName: secure", `"*.a.test"`, "", "x.a.test/ https"},
		"one port":               {"bank", ", port: 443", "", "", "x.a.test/ https"},
		"labels":                 {"shop", ", sectionName: sales", "", "", "b.test/ http"},
		"other labels":           {"bank", ", sectionName: sales", "", "NotAllowedByListeners", ""},
		"own namespace":          {"bank", ", sectionName: web", "", "NoMatchingParent", ""},
		"another kind of object": {"shop", ", sectionName: rpc", "", "NotAllowedByListeners", ""},
		"other hosts":            {"bank", "", "c.test", "NoMatchingListenerHostname", ""},
		"no such listener":       {"bank", ", sectionName: x", "", "NoMatchingParent", ""},
		"no such port":           {"bank", ", port: 81", "", "NoMatchingParent", ""},
	} {
		p, seen := translateGateways(t, infrastructure+gateways+fmt.Sprintf(`
kind: HTTPRoute
metadata: {namespace: %s, name: r}
spec:
  parentRefs: [{namespace: shop, name: open%s}, {name: unknown}, {kind: Service, group: "", name: main}]
  hostnames: [%s]
  rules: [{}]`, test.namespace, test.parent, test.hostnames))
		var got []string
		for _, r := range p.routes {
			got = append(got, strings.TrimSpace(r.Hosts[0]+r.Paths[0]+" "+strings.Join(r.Schemes, " ")))
		}
		slices.Sort(got)
		parents := seen.routes[0].parents
		if strings.Join(got, ", ") != test.want || len(parents) != 1 || parents[0].refused.reason != test.reason {
			t.Errorf("%s: got %q, %v", name, got, parents)
		}
	}
	p, seen := translateGateways(t, infrastructure+gateways+`
kind: HTTPRoute
metadata: {namespace: bank, name: r}
spec: {parentRefs: [{namespace: shop, name: main}], rules: [{}]}
---
kind: HTTPRoute
metadata: {namespace: bank, name: foreign}
spec: {parentRefs: [{name: main}], rules: [{}]}`)
	if len(p.routes) > 0 || len(seen.routes) != 1 || seen.routes[0].parents[0].refused.reason != "NotAllowedByListeners" {
		t.Errorf("got %v, %v", seen.routes, answers(p))
	}
}

func TestListeners(t *testing.T) {
	const grant = `
kind: ReferenceGrant
metadata: {namespace: bank, name: x}
spec: {from: [{group: gateway.networking.k8s.io, kind: Gateway, namespace: shop}], to: [{group: "", kind: Secret}]}
---`
	for _, test := range []struct{ listener, extra, refused, unresolved string }{
		{listener: "port: 80, protocol: HTTP"},
		{listener: "port: 80, protocol: TCP", refused: "UnsupportedProtocol"},
		{listener: "port: 80, protocol: http", refused: "UnsupportedProtocol"},
		{listener: "port: 8080, protocol: HTTP", refused: "PortUnavailable"},
		{listener: "port: 443, protocol: HTTPS, tls: {mode: Passthrough}", refused: "UnsupportedProtocol"},
		{listener: "port: 443, protocol: HTTPS", unresolved: "InvalidCertificateRef"},
		{listener: "port: 443, protocol: HTTPS, tls: {certificateRefs: [{name: cert}]}"},
		{listener: "port: 443, protocol: HTTPS, tls: {certificateRefs: [{name: cert, kind: Bucket}]}", unresolved: "InvalidCertificateRef"},
		{listener: "port: 443, protocol: HTTPS, tls: {certificateRefs: [{name: cert, namespace: bank}]}", unresolved: "RefNotPermitted"},
		{listener: "port: 443, protocol: HTTPS, tls: {certificateRefs: [{name: cert, namespace: bank}]}", extra: grant},
		{listener: "port: 80, protocol: HTTP, allowedRoutes: {kinds: [{kind: HTTPRoute}]}"},
		{listener: "port: 80, protocol: HTTP, allowedRoutes: {kinds: [{kind: HTTPRoute}, {kind: HTTPRoute, group: x.t}]}", unresolved: "InvalidRouteKinds"},
	} {
		p, seen := translateGateways(t, fmt.Sprintf(`%s%s
kind: Gateway
metadata: {namespace: shop, name: tried}
spec: {gatewayClassName: soaig, listeners: [{name: x, %s}]}`, infrastructure, test.extra, test.listener))
		g := seen.gateways["shop/tried"]
		l := g.listeners[0]
		if l.refused.reason != test.refused || l.unresolved.reason != test.unresolved || g.refused.exists() != (test.refused != "") {
			t.Errorf("%s: got %v, %v, %v", test.listener, l.refused, l.unresolved, g.refused)
		}
		if test.refused+test.unresolved == "" && len(p.secrets) != len(l.TLS.CertificateRefs) {
			t.Errorf("%s: got %v", test.listener, p.secrets)
		}
	}
}

func TestRefusedGateways(t *testing.T) {
	for field, want := range map[string]string{
		"addresses: [{value: 10.0.0.1}]":             "UnsupportedAddress",
		"tls: {frontend: {}}":                        "Invalid",
		"infrastructure: {parametersRef: {name: x}}": "InvalidParameters",
		"infrastructure: {labels: {a: b}}":           "",
	} {
		_, seen := translateGateways(t, fmt.Sprintf(`%s
kind: Gateway
metadata: {namespace: shop, name: tried}
spec: {gatewayClassName: soaig, listeners: [{name: x, port: 80, protocol: HTTP}], %s}`, infrastructure, field))
		if got := seen.gateways["shop/tried"]; got.refused.reason != want || got.listeners[0].refused.reason != want {
			t.Errorf("%s: got %v", field, got.refused)
		}
	}
}

// Other controllers have their own classes, and Soaig has no parameters.
func TestClasses(t *testing.T) {
	_, seen := translateGateways(t, `
kind: GatewayClass
metadata: {name: other}
spec: {controllerName: other.test/x}
---
kind: GatewayClass
metadata: {name: tuned}
spec: {controllerName: soaig.org/soaig, parametersRef: {name: x}}
---
kind: Gateway
metadata: {namespace: shop, name: a}
spec: {gatewayClassName: other}
---
kind: Gateway
metadata: {namespace: shop, name: b}
spec: {gatewayClassName: tuned}`)
	if len(seen.classes) != 1 || classProblem(seen.classes[0]).reason != "InvalidParameters" || len(seen.gateways) > 0 {
		t.Errorf("got %v", seen)
	}
}

// Two objects that ask for the same requests: the oldest one gets them, and an Ingress comes last.
func TestOldestRouteFirst(t *testing.T) {
	young := strings.ReplaceAll(httpRouteOf("a", `  rules: [{backendRefs: [{name: pods, port: 80}]}]`), "generation: 1", `creationTimestamp: "2026-01-02T00:00:00Z"`)
	old := strings.ReplaceAll(httpRouteOf("b", `  rules: [{backendRefs: [{name: orders, port: 8080}]}]`), "generation: 1", `creationTimestamp: "2026-01-01T00:00:00Z"`)
	p, _ := translateGateways(t, infrastructure+young+old)
	wantAnswers(t, "two routes", p, map[string]string{"/ prefix http 2": "shop.orders.8080", "/ prefix http 1": "shop.pods.80"})
}
