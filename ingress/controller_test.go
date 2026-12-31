package ingress

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/testcert"
	"github.com/soaig-org/soaig-core/internal/testdb"
	"github.com/soaig-org/soaig-core/internal/testkube"
	"github.com/soaig-org/soaig-core/plugins"
)

const (
	adminToken = "test-token-test-token-test-token"
)

// podToken names its account, as the tokens of Kubernetes do.
var podToken = "a." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"system:serviceaccount:soaig:ingress"}`)) + ".token"

// fixture is a controller between a cluster that is not a real one, and the real Admin API
// in HTTPS, which knows the controller by its account.
type fixture struct {
	*Controller
	t     *testing.T
	kube  *testkube.API
	admin *Admin
	store *store.Store
	log   *bytes.Buffer

	mu sync.Mutex
	// sent holds what the controller wrote in the cluster, by "METHOD path".
	sent map[string][]string
}

func newFixture(t *testing.T, settings store.Settings) *fixture {
	t.Helper()
	catalog, err := config.NewCatalog(api.Schemas, plugins.Folders("")...)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(t.Context(), testdb.New(t), catalog, pki.SigningKeys{ed25519.PrivateKey(make([]byte, ed25519.PrivateKeySize))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	keys, err := keyring.Parse(keyring.Generate())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseKeys(t.Context(), keys); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWorkspace(t.Context(), "kubernetes", settings); err != nil {
		t.Fatal(err)
	}
	kube := testkube.New(t)
	kube.Review(podToken, `{"authenticated":true,"audiences":["soaig"],"user":{"username":"system:serviceaccount:soaig:ingress",
		"extra":{"authentication.kubernetes.io/pod-name":["ingress-x"]}}}`)
	cluster, err := kubernetes.InCluster(kube.Server, kube.AccountDir)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(adminapi.New(adminapi.Options{
		Store: s, Token: adminToken, OpenAPI: api.OpenAPI, Schemas: api.Schemas, Logger: slog.New(slog.DiscardHandler),
		Pods:        &kubernetes.PodVerifier{Client: cluster, Audience: "soaig"},
		Controllers: map[string]string{"soaig:ingress": "kubernetes"},
	}))
	t.Cleanup(server.Close)
	f := &fixture{t: t, kube: kube, store: s, log: &bytes.Buffer{}, sent: map[string][]string{}}
	as := func(token string) *Admin {
		return &Admin{URL: server.URL, Workspace: "kubernetes", HTTP: server.Client(), Token: func() (string, error) { return token, nil }}
	}
	f.admin = as(adminToken)
	f.Controller = &Controller{
		Kubernetes: cluster, Admin: as(podToken), Class: "soaig", Domain: "cluster.local", Published: "soaig/gateway",
		Logger: slog.New(slog.NewTextHandler(f.log, nil)),
	}
	f.services = []kubernetes.Service{ordersService(t)}
	kube.Handle("POST", "/api/v1/namespaces/shop/events", f.record)
	return f
}

func (f *fixture) record(w http.ResponseWriter, r *http.Request) {
	content, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	f.sent[key] = append(f.sent[key], string(content))
	_, _ = io.WriteString(w, "{}")
}

// events returns the messages written since the last call.
func (f *fixture) events() []string {
	const key = "POST /api/v1/namespaces/shop/events"
	f.mu.Lock()
	defer f.mu.Unlock()
	var messages []string
	for _, content := range f.sent[key] {
		var event struct{ Message string }
		_ = json.Unmarshal([]byte(content), &event)
		messages = append(messages, event.Message)
	}
	delete(f.sent, key)
	return messages
}

func (f *fixture) sync(ingresses ...kubernetes.Ingress) {
	f.t.Helper()
	f.ingresses = append([]kubernetes.Ingress{}, ingresses...)
	if err := f.reconcile(f.t.Context(), true); err != nil {
		f.t.Fatal(err)
	}
}

// routes gives "service enabled" for the first path of each route of the workspace.
func (f *fixture) routes() map[string]string {
	f.t.Helper()
	found, err := f.admin.list(f.t.Context(), "routes")
	if err != nil {
		f.t.Fatal(err)
	}
	routes := map[string]string{}
	for _, r := range found {
		routes[r["paths"].([]any)[0].(string)] = fmt.Sprint(r["service"], " ", r["enabled"])
	}
	return routes
}

func (f *fixture) wantRoutes(want map[string]string) {
	f.t.Helper()
	if got := f.routes(); !maps.Equal(got, want) {
		f.t.Errorf("got %v, want %v", got, want)
	}
}

func (f *fixture) secret(files map[string]any) {
	f.kube.Handle("GET", "/api/v1/namespaces/shop/secrets/cert", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": files})
	})
}

func TestReconcile(t *testing.T) {
	f := newFixture(t, store.Settings{})
	other := ingressOf(t, "shop/other", 0, "b.test / Prefix orders web")
	other.Spec.IngressClassName = "nginx"
	f.sync(ingressOf(t, "shop/main", 0, "a.test /x Prefix orders web", "a.test /y Exact orders web"), other)
	f.wantRoutes(map[string]string{"/x": "shop.orders.web true", "/y": "shop.orders.web true"})
	f.sync(ingressOf(t, "shop/main", 0, "a.test /x Prefix orders rpc"))
	f.wantRoutes(map[string]string{"/x": "shop.orders.rpc true"})
	f.sync()
	f.wantRoutes(map[string]string{})
	if got := f.events(); len(got) > 0 {
		t.Errorf("got %v", got)
	}
}

// A reading of the cluster that is not complete must not remove anything.
func TestReconcileWaitsForTheCluster(t *testing.T) {
	f := newFixture(t, store.Settings{})
	f.sync(ingressOf(t, "shop/main", 0, "a.test /x Prefix orders web"))
	f.services = nil
	f.sync()
	f.services, f.ingresses = []kubernetes.Service{}, nil
	if err := f.reconcile(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	f.wantRoutes(map[string]string{"/x": "shop.orders.web true"})
}

// An API must never come back without the key that protected it.
func TestPluginsSurvive(t *testing.T) {
	f := newFixture(t, store.Settings{})
	main := ingressOf(t, "shop/main", 0, "a.test /x Prefix orders web", "a.test /y Prefix orders rpc", "a.test /z Prefix orders tls")
	f.sync(main)
	routes, err := f.admin.list(t.Context(), "routes")
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range routes {
		if r["service"] == "shop.orders.rpc" {
			f.addPlugin("rpc", "route", name)
		}
	}
	f.addPlugin("web", "service", "shop.orders.web")

	f.sync()
	f.wantRoutes(map[string]string{"/y": "shop.orders.rpc false"})
	services, err := f.admin.list(t.Context(), "services")
	if err != nil || len(services) != 2 || services["shop.orders.web"]["enabled"] != false || services["shop.orders.rpc"]["enabled"] != false {
		t.Errorf("got %v, %v", services, err)
	}
	f.sync(main)
	f.wantRoutes(map[string]string{"/x": "shop.orders.web true", "/y": "shop.orders.rpc true", "/z": "shop.orders.tls true"})
	if plugins, err := f.admin.list(t.Context(), "plugins"); err != nil || len(plugins) != 2 {
		t.Errorf("got %v, %v", plugins, err)
	}
}

func (f *fixture) addPlugin(name, scope, target string) {
	f.t.Helper()
	document := map[string]any{"name": name, "plugin": "key-auth", scope: target, "config": map[string]any{}}
	if err := f.admin.call(f.t.Context(), http.MethodPut, "plugins/"+name, document, nil); err != nil {
		f.t.Fatal(err)
	}
}

// The mistake of one Ingress does not stop the others.
func TestRefusedIngress(t *testing.T) {
	f := newFixture(t, store.Settings{Hosts: []string{"a.test"}})
	good, bad := ingressOf(t, "shop/good", 0, "a.test /x Prefix orders web"), ingressOf(t, "shop/bad", 1, "b.test /x Prefix orders web", "a.test /%zz Prefix orders web")
	f.sync(good, bad)
	f.wantRoutes(map[string]string{"/x": "shop.orders.web true"})
	got := f.events()
	if len(got) != 2 || !strings.Contains(got[0], "a.test/%zz is not served") || !strings.Contains(got[1], `b.test/x is not served: hosts.0: the workspace "kubernetes" may not serve b.test`) {
		t.Errorf("got %q", got)
	}
	f.sync(good, bad)
	if got := f.events(); len(got) > 0 {
		t.Errorf("told twice: %q", got)
	}
	f.warned["shop/bad"] = warning{f.warned["shop/bad"].messages, time.Now().Add(-time.Hour)}
	f.sync(good, bad)
	if got := f.events(); len(got) != 2 {
		t.Errorf("Kubernetes forgot them: %q", got)
	}

	f.Domain = "not a domain"
	f.sync(good)
	f.wantRoutes(map[string]string{})
	if got := f.events(); len(got) != 1 || !strings.Contains(got[0], "a.test/x is not served: host: ") {
		t.Errorf("got %q", got)
	}
}

func TestCertificates(t *testing.T) {
	f := newFixture(t, store.Settings{})
	ctx := t.Context()
	secure := ingressOf(t, "shop/main", 0, "a.test / Prefix orders web")
	secure.Spec.TLS = append(secure.Spec.TLS, struct {
		SecretName string `json:"secretName"`
	}{"cert"})
	given := func() []string {
		t.Helper()
		found, err := f.Admin.certificates(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var fingerprints []string
		for _, certificate := range found {
			fingerprints = append(fingerprints, certificate.fingerprint)
		}
		return slices.Sorted(slices.Values(fingerprints))
	}
	chain, key := testcert.New(t, time.Now().AddDate(0, 1, 0), "a.test")
	stranger, strangerKey := testcert.New(t, time.Now().AddDate(0, 1, 0), "c.test")

	for message, files := range map[string]map[string]any{
		"has no tls.crt and tls.key":   {"tls.crt": []byte(chain)},
		"must be a certificate in PEM": {"tls.crt": []byte("x"), "tls.key": []byte("x")},
		"names no host":                {"tls.crt": []byte(stranger), "tls.key": []byte(strangerKey)},
	} {
		f.secret(files)
		f.sync(secure)
		if got := f.events(); len(given()) != 0 || len(got) != 1 || !strings.Contains(got[0], message) {
			t.Errorf("%s: got %q", message, got)
		}
	}

	f.secret(map[string]any{"tls.crt": []byte(chain), "tls.key": []byte(key)})
	f.sync(secure)
	first := given()
	f.sync(secure)
	if len(first) != 1 || !slices.Equal(first, given()) || len(f.events()) > 0 {
		t.Errorf("got %v, then %v", first, given())
	}
	renewed, renewedKey := testcert.New(t, time.Now().AddDate(0, 2, 0), "a.test")
	f.secret(map[string]any{"tls.crt": []byte(renewed), "tls.key": []byte(renewedKey)})
	f.sync(secure)
	if got := given(); len(got) != 1 || slices.Equal(got, first) {
		t.Errorf("not renewed: %v", got)
	}

	// The certificate of an administrator is not the business of the controller.
	if err := f.admin.putCertificate(ctx, "main", []byte(chain), []byte(key)); err != nil {
		t.Fatal(err)
	}
	f.sync(ingressOf(t, "shop/main", 0, "a.test / Prefix orders web"))
	if got := given(); len(got) != 0 {
		t.Errorf("still there: %v", got)
	}
	if err := f.admin.deleteCertificate(ctx, "main"); err != nil {
		t.Error(err)
	}
}

func TestPublishedAddress(t *testing.T) {
	const path = "/apis/networking.k8s.io/v1/namespaces/shop/ingresses/main/status"
	f := newFixture(t, store.Settings{})
	f.kube.Handle("PATCH", path, f.record)
	main := ingressOf(t, "shop/main", 0, "a.test / Prefix orders web")
	for name, test := range map[string]struct{ service, current, want string }{
		"load balancer":         {`{"type":"LoadBalancer"}`, `[]`, `[{"hostname":"lb.test"}]`},
		"already there":         {`{"type":"LoadBalancer"}`, `[{"hostname":"lb.test"}]`, ``},
		"inside of the cluster": {`{"type":"ClusterIP","clusterIP":"10.0.0.9"}`, `[]`, `[{"ip":"10.0.0.9"}]`},
	} {
		gateway := serviceOf(t, "soaig/gateway", test.service)
		if gateway.Spec.Type == "LoadBalancer" {
			gateway.Status.LoadBalancer.Ingress = []kubernetes.Address{{Hostname: "lb.test"}}
		}
		main.Status.LoadBalancer.Ingress = parse[[]kubernetes.Address](t, test.current)
		f.services = []kubernetes.Service{ordersService(t), gateway}
		f.sync(main)
		sent := strings.Join(f.sent["PATCH "+path], "")
		delete(f.sent, "PATCH "+path)
		if (sent == "") != (test.want == "") || !strings.Contains(sent, test.want) {
			t.Errorf("%s: got %s", name, sent)
		}
	}
	f.kube.Handle("PATCH", path, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"no right"}`, http.StatusForbidden)
	})
	f.kube.Handle("POST", "/api/v1/namespaces/shop/events", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "", http.StatusForbidden) })
	main.Annotations = map[string]string{foreignAnnotations + "x": ""}
	main.Status.LoadBalancer.Ingress = nil
	f.sync(main) // these texts are a help, not a condition
	if log := f.log.String(); !strings.Contains(log, "no right") || !strings.Contains(log, "cannot write an event") {
		t.Errorf("got %s", log)
	}
}

// Run reads the cluster, then follows its changes.
func TestRun(t *testing.T) {
	f := newFixture(t, store.Settings{})
	started := make(chan struct{})
	changes := make(chan string)
	serve := func(page string, follow bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("watch") == "" {
				_, _ = io.WriteString(w, page)
				return
			}
			w.(http.Flusher).Flush()
			if follow {
				close(started)
				_, _ = io.WriteString(w, <-changes)
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		}
	}
	f.services = nil
	f.kube.Handle("GET", kubernetes.IngressesPath, serve(`{"items":[]}`, true))
	f.kube.Handle("GET", kubernetes.ServicesPath, serve(`{"items":[]}`, false))
	f.GatewayController = controllerName // the cluster does not have the Gateway API
	for _, path := range []string{kubernetes.GatewayClassesPath, kubernetes.GatewaysPath, kubernetes.HTTPRoutesPath, kubernetes.ReferenceGrantsPath} {
		f.kube.Handle("GET", path, http.NotFound)
	}
	f.kube.Handle("GET", kubernetes.NamespacesPath, serve(`{"items":[]}`, false))
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx) }()
	<-started
	object, _ := json.Marshal(ingressOf(t, "shop/main", 0, "a.test /x Prefix orders web"))
	changes <- `{"type":"ADDED","object":` + string(object) + `}`
	for deadline := time.Now().Add(20 * time.Second); len(f.routes()) == 0 && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	f.wantRoutes(map[string]string{"/x": "shop.orders.web true"})
	stop()
	<-done
}

// fakeAdmin answers with a status and a body for each "METHOD collection", 200 and "{}" by default.
func fakeAdmin(t *testing.T, answers map[string]string) *Admin {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		collection := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/kubernetes/"), "/")[0]
		answer, found := answers[r.Method+" "+collection]
		if !found {
			answer = "{}"
		}
		if body, failed := strings.CutPrefix(answer, "422 "); failed {
			w.WriteHeader(http.StatusUnprocessableEntity)
			answer = body
		}
		if answer == "500" {
			w.WriteHeader(http.StatusInternalServerError)
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	return &Admin{URL: server.URL, Workspace: "kubernetes", HTTP: server.Client(), Token: func() (string, error) { return "x", nil }}
}

func TestFailures(t *testing.T) {
	kube := testkube.New(t)
	api, err := kubernetes.InCluster(kube.Server, kube.AccountDir)
	if err != nil {
		t.Fatal(err)
	}
	secure := ingressOf(t, "shop/main", 0, "a.test / Prefix orders web")
	secure.Spec.TLS = append(secure.Spec.TLS, struct {
		SecretName string `json:"secretName"`
	}{"cert"})
	seen := cluster{ingresses: []kubernetes.Ingress{secure}, services: []kubernetes.Service{ordersService(t)}}
	for name, test := range map[string]struct {
		answers map[string]string
		want    string
	}{
		"services":     {map[string]string{"GET services": "500"}, "answered 500: no explanation"},
		"routes":       {map[string]string{"GET routes": "500"}, "answered 500"},
		"upstreams":    {map[string]string{"GET upstreams": "500"}, "answered 500"},
		"plugins":      {map[string]string{"GET plugins": "500"}, "answered 500"},
		"certificates": {map[string]string{"GET certificates": "500"}, "answered 500"},
		"old certificate": {map[string]string{
			"GET certificates": `{"items":[{"name":"ingress.shop.old"},{"name":"main"}]}`, "DELETE certificates": "500",
		}, "answered 500"},
		"not JSON": {map[string]string{"GET services": "<html>"}, "invalid character"},
		"another problem": {map[string]string{
			"PUT config": `422 {"error":{"message":"Not valid.","problems":[{"entity":"plugin/x","message":"names a service"}]}}`,
		}, "plugin/x: names a service"},
		"secret": {nil, "403: forbidden"},
	} {
		c := &Controller{
			Kubernetes: api, Admin: fakeAdmin(t, test.answers), Class: "soaig", Logger: slog.New(slog.DiscardHandler),
			cluster: seen,
		}
		if err := c.reconcile(t.Context(), false); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestAdminUnreachable(t *testing.T) {
	a := fakeAdmin(t, nil)
	a.Token = func() (string, error) { return "", io.ErrUnexpectedEOF }
	if _, err := a.list(t.Context(), "routes"); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("got %v", err)
	}
	for _, address := range []string{"\x00", "http://127.0.0.1:1"} {
		a = fakeAdmin(t, nil)
		a.URL = address
		if _, err := a.list(t.Context(), "routes"); err == nil {
			t.Errorf("%q answers", address)
		}
	}
}
