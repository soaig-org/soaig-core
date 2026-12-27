package ingress

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

func parse[T any](t *testing.T, document string) T {
	t.Helper()
	var object T
	if err := json.Unmarshal([]byte(document), &object); err != nil {
		t.Fatal(err)
	}
	return object
}

// ingressOf describes an Ingress created at a minute, with the "spec" of its paths:
// host, path, type, service and port, separated by spaces.
func ingressOf(t *testing.T, key string, minute int, paths ...string) kubernetes.Ingress {
	t.Helper()
	namespace, name, _ := strings.Cut(key, "/")
	var rules []string
	for _, path := range paths {
		f := strings.Split(path, " ")
		port := `"number":` + f[4]
		if f[4][0] > '9' {
			port = `"name":"` + f[4] + `"`
		}
		rules = append(rules, fmt.Sprintf(`{"host":%q,"http":{"paths":[{"path":%q,"pathType":%q,"backend":{"service":{"name":%q,"port":{%s}}}}]}}`,
			f[0], f[1], f[2], f[3], port))
	}
	return parse[kubernetes.Ingress](t, fmt.Sprintf(`{"metadata":{"namespace":%q,"name":%q,"uid":"u","creationTimestamp":"2026-01-01T00:%02d:00Z"},
		"spec":{"ingressClassName":"soaig","rules":[%s]}}`, namespace, name, minute, strings.Join(rules, ",")))
}

func serviceOf(t *testing.T, key, spec string) kubernetes.Service {
	t.Helper()
	namespace, name, _ := strings.Cut(key, "/")
	return parse[kubernetes.Service](t, fmt.Sprintf(`{"metadata":{"namespace":%q,"name":%q},"spec":%s}`, namespace, name, spec))
}

func ordersService(t *testing.T) kubernetes.Service {
	return serviceOf(t, "shop/orders", `{"type":"ClusterIP","clusterIP":"10.0.0.1","ports":[
		{"name":"web","port":8080},{"name":"rpc","port":9000,"appProtocol":"kubernetes.io/h2c"},{"name":"tls","port":8443,"appProtocol":"HTTPS"}]}`)
}

func translateIngresses(ingresses []kubernetes.Ingress, services []kubernetes.Service) *plan {
	for i := range ingresses {
		ingresses[i].Spec.IngressClassName = "soaig"
	}
	p, _ := translate(cluster{ingresses: ingresses, services: services}, options{class: "soaig", domain: "cluster.local"})
	return p
}

// served gives "service protocol port enabled" for each address of a plan.
func served(p *plan) map[string]string {
	found := map[string]string{}
	for _, r := range p.routes {
		s := p.services[r.Service]
		found[strings.Join(r.Hosts, ",")+r.Paths[0]+" "+r.PathType] = fmt.Sprintf("%s %s %s:%d %v", s.Name, s.Protocol, s.Host, s.Port, s.Enabled)
	}
	return found
}

func TestTranslate(t *testing.T) {
	p := translateIngresses([]kubernetes.Ingress{ingressOf(t, "shop/main", 0,
		"a.test / Prefix orders web",
		"a.test /exact/ Exact orders 8080",
		"*.a.test /rpc/ Prefix orders rpc",
		" /any ImplementationSpecific orders tls",
	)}, []kubernetes.Service{ordersService(t)})
	want := map[string]string{
		"a.test/ prefix":      "shop.orders.web http orders.shop.svc.cluster.local:8080 true",
		"a.test/exact/ exact": "shop.orders.8080 http orders.shop.svc.cluster.local:8080 true",
		"*.a.test/rpc prefix": "shop.orders.rpc grpc orders.shop.svc.cluster.local:9000 true",
		"/any prefix":         "shop.orders.tls https orders.shop.svc.cluster.local:8443 true",
	}
	if got := served(p); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v", got)
	}
	if len(p.warnings) > 0 {
		t.Errorf("got %v", p.warnings)
	}
}

func TestTranslateDefaultBackend(t *testing.T) {
	ingress := parse[kubernetes.Ingress](t, `{"metadata":{"namespace":"shop","name":"rest"},"spec":{
		"defaultBackend":{"service":{"name":"orders","port":{"name":"web"}}},
		"tls":[{"secretName":"cert"},{}]}}`)
	p := translateIngresses([]kubernetes.Ingress{ingress}, []kubernetes.Service{ordersService(t)})
	if got := served(p); len(got) != 1 || !strings.HasPrefix(got["/ prefix"], "shop.orders.web ") {
		t.Errorf("got %v", got)
	}
	if users := p.secrets[secret{"shop", "cert"}]; len(p.secrets) != 1 || !slices.Equal(users, []string{"shop/rest"}) {
		t.Errorf("got %v", p.secrets)
	}
}

// A path whose service cannot be used must not reach the service of a shorter path.
func TestTranslateServicesThatCannotWork(t *testing.T) {
	services := []kubernetes.Service{ordersService(t), serviceOf(t, "shop/outside", `{"type":"ExternalName","externalName":"metadata.internal","ports":[{"port":80}]}`)}
	for path, message := range map[string]string{
		"a.test /x Prefix missing 80": "does not exist", "a.test /x Prefix missing web": "does not exist",
		"a.test /x Prefix outside 80": "ExternalName", "a.test /x Prefix orders 81": "has no port 81",
	} {
		p := translateIngresses([]kubernetes.Ingress{ingressOf(t, "shop/main", 0, path)}, services)
		if got := served(p)["a.test/x prefix"]; !strings.HasSuffix(got, " false") {
			t.Errorf("%s: got %q", path, got)
		}
		if got := p.warnings["shop/main"]; len(got) != 1 || !strings.Contains(got[0], message) {
			t.Errorf("%s: got %v", path, got)
		}
	}
}

func TestTranslateWarnings(t *testing.T) {
	services := []kubernetes.Service{ordersService(t)}
	older := ingressOf(t, "shop/older", 1, "a.test /x Prefix orders web", "a.test /x/ Prefix orders web")
	newer := ingressOf(t, "shop/a-newer", 2, "a.test /x Prefix orders tls", "a.test /x Exact orders tls")
	newer.Annotations = map[string]string{"nginx.ingress.kubernetes.io/ssl-redirect": "true", "nginx.ingress.kubernetes.io/auth-url": "x", "other": "y"}
	bucket := parse[kubernetes.Ingress](t, `{"metadata":{"namespace":"shop","name":"bucket"},"spec":{"defaultBackend":{"resource":{"kind":"Bucket"}}}}`)
	p := translateIngresses([]kubernetes.Ingress{newer, older, bucket}, services)
	got := served(p)
	if len(got) != 2 || !strings.HasPrefix(got["a.test/x prefix"], "shop.orders.web ") || !strings.HasPrefix(got["a.test/x exact"], "shop.orders.tls ") {
		t.Errorf("got %v", got)
	}
	want := map[string][]string{
		"shop/a-newer": {
			"Soaig ignores the annotations of ingress-nginx: auth-url, ssl-redirect. Use its plugins instead.",
			"a.test/x is already served by the Ingress shop/older.",
		},
		"shop/bucket": {"/ has no service: Soaig does not know the other backends."},
	}
	if fmt.Sprint(p.warnings) != fmt.Sprint(want) {
		t.Errorf("got %v", p.warnings)
	}
}

// The name of a route is what its plugins hold on to.
func TestNamesFollowTheAddress(t *testing.T) {
	services := []kubernetes.Service{ordersService(t)}
	names := func(paths ...string) map[string]string {
		found := map[string]string{}
		for name, r := range translateIngresses([]kubernetes.Ingress{ingressOf(t, "shop/main", 0, paths...)}, services).routes {
			found[r.Paths[0]] = name
		}
		return found
	}
	before := names("a.test /x Prefix orders web", "a.test /y Prefix orders web")
	after := names("a.test /new Prefix orders web", "a.test /y Prefix orders tls", "a.test /x Prefix orders web")
	if before["/x"] != after["/x"] || before["/y"] != after["/y"] || before["/x"] == before["/y"] {
		t.Errorf("got %v, then %v", before, after)
	}

	long := strings.Repeat("n", 200)
	p := translateIngresses([]kubernetes.Ingress{ingressOf(t, "shop/"+long, 0, "a.test / Prefix "+long+" 80", "a.test /b Prefix "+long+"b 80")}, nil)
	if len(p.routes) != 2 || len(p.services) != 2 {
		t.Errorf("got %v", p)
	}
	for name, r := range p.routes {
		if !config.ValidName(name) || !config.ValidName(r.Service) {
			t.Errorf("%s is not a valid name", name)
		}
	}
	if name := (secret{"shop", long}).certificate(); !config.ValidName(name) || !strings.HasPrefix(name, certificatePrefix) {
		t.Errorf("got %s", name)
	}
}
