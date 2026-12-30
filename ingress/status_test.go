package ingress

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/testcert"
)

const gatewayAPI = "/apis/gateway.networking.k8s.io/v1/"

// follow gives manifests to the controller, and returns the statuses that it wrote, by object.
// The next call has them, as in a cluster.
func (f *fixture) follow(manifests string) map[string]string {
	f.t.Helper()
	f.GatewayController = controllerName
	before := f.cluster
	f.cluster = clusterOf(f.t, published+manifests)
	statuses := map[string]string{}
	for i := range f.classes {
		remember(f.classes[i].Key(), &f.classes[i].Status, before.classes, func(c kubernetes.GatewayClass) (string, kubernetes.GatewayClassStatus) { return c.Key(), c.Status })
		answerStatus(f, gatewayAPI+"gatewayclasses/"+f.classes[i].Name, "class", &f.classes[i].Status, statuses)
	}
	for i := range f.gateways {
		remember(f.gateways[i].Key(), &f.gateways[i].Status, before.gateways, func(g kubernetes.Gateway) (string, kubernetes.GatewayStatus) { return g.Key(), g.Status })
		answerStatus(f, gatewayAPI+"namespaces/shop/gateways/"+f.gateways[i].Name, f.gateways[i].Name, &f.gateways[i].Status, statuses)
	}
	for i := range f.httpRoutes {
		if len(f.httpRoutes[i].Status.Parents) == 0 {
			remember(f.httpRoutes[i].Key(), &f.httpRoutes[i].Status, before.httpRoutes, func(r kubernetes.HTTPRoute) (string, kubernetes.HTTPRouteStatus) { return r.Key(), r.Status })
		}
		answerStatus(f, gatewayAPI+"namespaces/shop/httproutes/"+f.httpRoutes[i].Name, f.httpRoutes[i].Name, &f.httpRoutes[i].Status, statuses)
	}
	if err := f.reconcile(f.t.Context(), true); err != nil {
		f.t.Fatal(err)
	}
	return statuses
}

func remember[T, S any](key string, target *S, before []T, read func(T) (string, S)) {
	for _, object := range before {
		if found, status := read(object); found == key {
			*target = status
		}
	}
}

func answerStatus[S any](f *fixture, path, name string, target *S, statuses map[string]string) {
	f.kube.Handle("PATCH", path+"/status", func(w http.ResponseWriter, r *http.Request) {
		var sent struct{ Status S }
		_ = json.NewDecoder(r.Body).Decode(&sent)
		f.mu.Lock()
		defer f.mu.Unlock()
		*target = sent.Status
		content, _ := json.Marshal(sent.Status)
		statuses[name] = string(content)
		_, _ = io.WriteString(w, "{}")
	})
}

// facts gives "Type=Status Reason" for each condition.
func facts(conditions []kubernetes.Condition) string {
	var all []string
	for _, c := range conditions {
		all = append(all, c.Type+"="+c.Status+" "+c.Reason)
	}
	return strings.Join(all, ", ")
}

const listenerWorks = "Accepted=True Accepted, Conflicted=False NoConflicts, Programmed=True Programmed, ResolvedRefs=True ResolvedRefs"

func TestStatuses(t *testing.T) {
	f := newFixture(t, store.Settings{})
	works := httpRouteOf("works", "  rules: [{backendRefs: [{name: orders, port: 8080}]}]")
	told := f.follow(infrastructure + works + httpRouteOf("broken", "  hostnames: [b.test]\n  rules: [{backendRefs: [{name: missing, port: 1}]}]"))
	if got := slices.Sorted(maps.Keys(told)); !slices.Equal(got, []string{"broken", "class", "main", "works"}) {
		t.Fatalf("got %v", got)
	}
	class, main := f.classes[0].Status, f.gateways[0].Status
	if facts(class.Conditions) != "Accepted=True Accepted" || !slices.Equal(class.SupportedFeatures, features) {
		t.Errorf("got %v", class)
	}
	if facts(main.Conditions) != "Accepted=True Accepted, Programmed=True Programmed" || fmt.Sprint(main.Addresses) != "[{IPAddress 10.0.0.9}]" {
		t.Errorf("got %v", main)
	}
	if web := main.Listeners[0]; facts(web.Conditions) != listenerWorks || web.AttachedRoutes != 2 || web.SupportedKinds[0].Kind != "HTTPRoute" {
		t.Errorf("got %v", web)
	}
	for i, want := range []string{"Accepted=True Accepted, ResolvedRefs=True ResolvedRefs", "Accepted=True Accepted, ResolvedRefs=False BackendNotFound"} {
		if got := f.httpRoutes[i].Status.Parents; len(got) != 1 || got[0].ControllerName != controllerName || facts(got[0].Conditions) != want {
			t.Errorf("got %v", got)
		}
	}

	if told := f.follow(infrastructure + works + httpRouteOf("broken", "  hostnames: [b.test]\n  rules: [{backendRefs: [{name: missing, port: 1}]}]")); len(told) > 0 {
		t.Errorf("told twice: %v", told)
	}

	// A new version of an object is told again. A fact that did not change keeps its date.
	f.gateways[0].Status.Conditions[0].LastTransitionTime = "2026-01-01T00:00:00Z"
	f.follow(strings.ReplaceAll(infrastructure+works, "generation: 1", "generation: 2"))
	if got := f.gateways[0].Status.Conditions[0]; got.ObservedGeneration != 2 || got.LastTransitionTime != "2026-01-01T00:00:00Z" {
		t.Errorf("got %v", got)
	}
}

func TestStatusesOfRefusedGateways(t *testing.T) {
	f := newFixture(t, store.Settings{})
	f.follow(`
kind: GatewayClass
metadata: {name: soaig}
spec: {controllerName: soaig.org/soaig}
---
kind: Gateway
metadata: {namespace: shop, name: refused}
spec: {gatewayClassName: soaig, addresses: [{value: 10.0.0.1}], listeners: [{name: x, port: 80, protocol: HTTP}]}
---
kind: Gateway
metadata: {namespace: shop, name: half}
spec: {gatewayClassName: soaig, listeners: [{name: x, port: 80, protocol: HTTP}, {name: y, port: 90, protocol: HTTP}]}
---
kind: Gateway
metadata: {namespace: shop, name: none}
spec: {gatewayClassName: soaig, listeners: [{name: y, port: 90, protocol: HTTP}]}`)
	for i, want := range []string{
		"Accepted=False UnsupportedAddress, Programmed=False Invalid",
		"Accepted=True ListenersNotValid, Programmed=True Programmed",
		"Accepted=False ListenersNotValid, Programmed=False Invalid",
	} {
		if got := facts(f.gateways[i].Status.Conditions); got != want {
			t.Errorf("%s: got %s", f.gateways[i].Name, got)
		}
	}
	if got := f.gateways[1].Status.Listeners[1]; !strings.HasPrefix(facts(got.Conditions), "Accepted=False PortUnavailable") || len(got.SupportedKinds) > 0 {
		t.Errorf("got %v", got)
	}
}

func TestGatewayAddresses(t *testing.T) {
	balancer := serviceOf(t, "soaig/gateway", `{"type":"LoadBalancer"}`)
	for ingress, want := range map[string]string{
		`[]`:                       `[]`,
		`[{"hostname":"lb.test"}]`: `[{Hostname lb.test}]`,
		`[{"ip":"10.0.0.7"},{}]`:   `[{IPAddress 10.0.0.7}]`,
	} {
		balancer.Status.LoadBalancer.Ingress = parse[[]kubernetes.Address](t, ingress)
		if got := fmt.Sprint(gatewayAddresses(&balancer)); got != want {
			t.Errorf("got %s", got)
		}
	}
	c := &Controller{}
	status, changed := c.gatewayStatus(&gateway{}, nil)
	if !changed || facts(status.Conditions) != "Accepted=True Accepted, Programmed=False AddressNotAssigned" {
		t.Errorf("got %v", status)
	}
}

// What the other controllers say of a route stays there.
func TestForeignStatus(t *testing.T) {
	f := newFixture(t, store.Settings{})
	f.follow(infrastructure + strings.TrimSuffix(httpRouteOf("r", "  rules: [{}]"), "---") + `
status: {parents: [{controllerName: other.test/x, parentRef: {name: other}, conditions: [{type: Accepted, status: "True"}]}]}`)
	got := f.httpRoutes[0].Status.Parents
	if len(got) != 2 || got[0].ControllerName != "other.test/x" || facts(got[0].Conditions) != "Accepted=True " || got[1].ControllerName != controllerName {
		t.Errorf("got %v", got)
	}
}

// The control plane refuses one route: the whole object is not served, and says why.
func TestRefusedHTTPRoute(t *testing.T) {
	f := newFixture(t, store.Settings{Hosts: []string{"a.test"}})
	f.follow(infrastructure + httpRouteOf("bad", `
  hostnames: [a.test, b.test]
  rules: [{matches: [{path: {type: Exact, value: /bad}}], backendRefs: [{name: orders, port: 8080}]}]`) + httpRouteOf("good", `
  hostnames: [a.test]
  rules: [{matches: [{path: {type: Exact, value: /good}}], backendRefs: [{name: orders, port: 8080}]}]`) + httpRouteOf("header", `
  hostnames: [a.test]
  rules:
  - filters: [{type: RequestHeaderModifier, requestHeaderModifier: {set: [{name: "not a header", value: x}]}}]
    backendRefs: [{name: orders, port: 8080}]`))
	f.wantRoutes(map[string]string{"/good": "shop.orders.8080 true"})
	for i, want := range []string{"may not serve b.test", "", "not served"} {
		accepted := f.httpRoutes[i].Status.Parents[0].Conditions[0]
		if (want == "") != (accepted.Status == "True") || !strings.Contains(accepted.Message, want) {
			t.Errorf("got %v", accepted)
		}
	}
}

// The filters of a route are plugins of the controller. Those of people stay, and a filter
// that needs the same one is refused.
func TestOwnPlugins(t *testing.T) {
	f := newFixture(t, store.Settings{})
	redirected := infrastructure + httpRouteOf("r", "  rules: [{filters: [{type: RequestRedirect, requestRedirect: {scheme: https}}]}]")
	plugins := func() map[string]map[string]any {
		found, err := f.admin.list(t.Context(), "plugins")
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	f.follow(redirected)
	routes, err := f.admin.list(t.Context(), "routes")
	if err != nil || len(routes) != 1 || len(plugins()) != 1 {
		t.Fatalf("got %v, %v, %v", routes, plugins(), err)
	}
	f.follow(infrastructure)
	if got := plugins(); len(got) > 0 {
		t.Errorf("still there: %v", got)
	}

	f.follow(infrastructure + httpRouteOf("r", "  rules: [{backendRefs: [{name: orders, port: 8080}, {name: orders, port: 8081}]}]"))
	for name := range routes {
		document := map[string]any{"name": "people", "plugin": "redirect", "route": name, "config": map[string]any{"scheme": "https"}}
		if err := f.admin.call(t.Context(), http.MethodPut, "plugins/people", document, nil); err != nil {
			t.Fatal(err)
		}
	}
	f.follow(redirected)
	if got := f.httpRoutes[0].Status.Parents[0].Conditions[0]; got.Status != "False" || !strings.Contains(got.Message, "that people already runs") {
		t.Errorf("got %v", got)
	}

	// The route is disabled with its plugin, and keeps the upstream of its service.
	for name, r := range f.mustList("routes") {
		if r["enabled"] != false || routes[name] == nil {
			t.Errorf("got %v", r)
		}
	}
	if upstreams, got := f.mustList("upstreams"), plugins(); len(upstreams) != 1 || len(got) != 1 || got["people"] == nil {
		t.Errorf("got %v, %v", upstreams, got)
	}
}

func (f *fixture) mustList(collection string) map[string]map[string]any {
	f.t.Helper()
	found, err := f.admin.list(f.t.Context(), collection)
	if err != nil {
		f.t.Fatal(err)
	}
	return found
}

// A listener shows its certificate for all its names, even the ones that no route serves.
func TestCertificatesOfGateways(t *testing.T) {
	f := newFixture(t, store.Settings{})
	secure := infrastructure + `
kind: Gateway
metadata: {namespace: shop, name: secure}
spec:
  gatewayClassName: soaig
  listeners: [{name: tls, port: 443, protocol: HTTPS, tls: {certificateRefs: [{name: cert}]}}]
---`
	give := func(names ...string) {
		chain, key := testcert.New(t, time.Now().AddDate(0, 1, 0), names...)
		f.secret(map[string]any{"tls.crt": []byte(chain), "tls.key": []byte(key)})
	}
	hosts := func() string {
		var found struct{ Items []struct{ Hosts []string } }
		if err := f.admin.call(t.Context(), http.MethodGet, "certificates", nil, &found); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(found.Items)
	}
	status := func() string { return facts(f.gateways[1].Status.Listeners[0].Conditions) }

	f.secret(map[string]any{"tls.crt": []byte("x"), "tls.key": []byte("x")})
	f.follow(secure)
	if got := status(); !strings.HasSuffix(got, "Programmed=False Invalid, ResolvedRefs=False InvalidCertificateRef") || hosts() != "[]" {
		t.Errorf("got %s, %s", got, hosts())
	}
	give("*", "*.a.test", "b.test", "b.test")
	f.follow(secure)
	if got := status(); got != listenerWorks || hosts() != "[{[*.a.test b.test]}]" {
		t.Errorf("got %s, %s", got, hosts())
	}
	f.wantRoutes(map[string]string{namingPath: "gateway-api false"})

	give("*")
	f.follow(secure)
	f.wantRoutes(map[string]string{})
	f.follow(infrastructure)
	if got := hosts(); got != "[]" {
		t.Errorf("still there: %s", got)
	}
}

// A status that Kubernetes does not take is only logged, unless the object changed meanwhile.
func TestStatusRefused(t *testing.T) {
	f := newFixture(t, store.Settings{})
	f.GatewayController = controllerName
	f.cluster = clusterOf(t, published+infrastructure)
	f.kube.Handle("PATCH", gatewayAPI+"gatewayclasses/soaig/status", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "", http.StatusConflict) })
	if err := f.reconcile(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if log := f.log.String(); strings.Count(log, "cannot write a status") != 1 || !strings.Contains(log, "kind=Gateway ") {
		t.Errorf("got %s", log)
	}
}

// The secret is right, and the control plane refuses its hosts, now or later.
func TestRefusedCertificateOfGateway(t *testing.T) {
	f := newFixture(t, store.Settings{Hosts: []string{"a.test"}})
	secure := infrastructure + `
kind: Gateway
metadata: {namespace: shop, name: secure}
spec:
  gatewayClassName: soaig
  listeners: [{name: tls, port: 443, protocol: HTTPS, tls: {certificateRefs: [{name: cert}]}}]
---`
	give := func(names ...string) {
		chain, key := testcert.New(t, time.Now().AddDate(0, 1, 0), names...)
		f.secret(map[string]any{"tls.crt": []byte(chain), "tls.key": []byte(key)})
	}
	want := func(programmed string) {
		t.Helper()
		f.follow(secure)
		conditions := f.gateways[1].Status.Listeners[0].Conditions
		if got := facts(conditions); got != strings.Replace(listenerWorks, "Programmed=True Programmed", programmed, 1) {
			t.Errorf("got %s", got)
		}
		if strings.Contains(programmed, "False") && !strings.Contains(conditions[2].Message, "secret cert is not used: names no host of the workspace") {
			t.Errorf("got %q", conditions[2].Message)
		}
	}
	give("b.test")
	want("Programmed=False Invalid")
	give("a.test", "b.test") // one of them is enough
	want("Programmed=True Programmed")
	if _, err := f.store.UpdateWorkspace(t.Context(), "kubernetes", func(s *store.Settings) { s.Hosts = []string{"c.test"} }); err != nil {
		t.Fatal(err)
	}
	want("Programmed=False Invalid")
}
