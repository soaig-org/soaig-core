package adminapi_test

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/releases"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/testdb"
	"github.com/soaig-org/soaig-core/internal/testjq"
	"github.com/soaig-org/soaig-core/internal/testplugins"
)

const token = "test-token-test-token-test-token"

type client struct {
	t       *testing.T
	handler http.Handler
	// bearer is the token to send, the one of the administrator when empty.
	bearer string
}

func (c client) as(bearer string) client {
	c.bearer = bearer
	return c
}

func handler(t *testing.T, s adminapi.Store, now func() time.Time) http.Handler {
	t.Helper()
	return newHandler(t, s, now, adminapi.Addresses{})
}

func newHandler(t *testing.T, s adminapi.Store, now func() time.Time, addresses adminapi.Addresses) http.Handler {
	t.Helper()
	return handlerWith(t, s, func(o *adminapi.Options) { o.Now, o.Addresses = now, addresses })
}

func newCatalog(t *testing.T) *config.Catalog {
	t.Helper()
	catalog, err := config.NewCatalog(api.Schemas, testplugins.Folders()...)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func handlerWith(t *testing.T, s adminapi.Store, change func(*adminapi.Options)) http.Handler {
	t.Helper()
	options := adminapi.Options{
		Store: s, Token: token, OpenAPI: api.OpenAPI, Schemas: api.Schemas,
		Portal:       http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewerRelease: func() *releases.Release { return nil },
	}
	change(&options)
	return adminapi.New(options)
}

// newClient returns the control plane of an installation where a password is enough.
func newClient(t *testing.T) (client, *store.Store) {
	t.Helper()
	c, s, url := newInstallation(t)
	execute(t, url, "UPDATE second_factor SET methods = '{}'")
	return c, s
}

func newInstallation(t *testing.T) (client, *store.Store, string) {
	t.Helper()
	url := testdb.New(t)
	s, err := store.Open(t.Context(), url, newCatalog(t), pki.SigningKeys{ed25519.PrivateKey(make([]byte, ed25519.PrivateKeySize))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return client{t: t, handler: handler(t, s, nil)}, s, url
}

func execute(t *testing.T, url, statement string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(t.Context())) }()
	if _, err := conn.Exec(t.Context(), statement); err != nil {
		t.Fatal(err)
	}
}

// do checks the status and returns the decoded answer.
func (c client) do(method, path, body string, status int) map[string]any {
	c.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+cmp.Or(c.bearer, token))
	response := httptest.NewRecorder()
	c.handler.ServeHTTP(response, request)
	if response.Code != status {
		c.t.Fatalf("%s %s: got %d, want %d: %s", method, path, response.Code, status, response.Body)
	}
	checkContract(c.t, method, request.URL.RequestURI(), response)
	document := map[string]any{}
	if response.Body.Len() > 0 {
		if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
			c.t.Fatal(err)
		}
	}
	return document
}

func (c client) code(document map[string]any) string {
	c.t.Helper()
	return document["error"].(map[string]any)["code"].(string)
}

func names(document map[string]any) []string {
	var names []string
	for _, item := range document["items"].([]any) {
		names = append(names, item.(map[string]any)["name"].(string))
	}
	return names
}

func TestAuthentication(t *testing.T) {
	h := handler(t, fakeStore{}, nil)
	for _, header := range []string{"", "Bearer", "Bearer wrong", "Basic " + token, token} {
		request := httptest.NewRequest("GET", "/v1/plugins", nil)
		request.Header.Set("Authorization", header)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%q: got %d", header, response.Code)
		}
	}
	request := httptest.NewRequest("GET", "/v1/plugins", nil)
	request.Header.Set("Authorization", "bearer "+token)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Errorf("got %d", response.Code)
	}
}

func TestPublicEndpoints(t *testing.T) {
	c, s := newClient(t)
	for path, want := range map[string]string{"/healthz": `"ok"`, "/readyz": `"ready"`, "/openapi.yaml": "openapi: 3.1", "/schemas/key.json": "sha256", "/none": "not_found"} {
		response := httptest.NewRecorder()
		c.handler.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("%s: got %s", path, response.Body)
		}
	}
	s.Close()
	c.do("GET", "/readyz", "", http.StatusServiceUnavailable)
	if got := c.code(c.do("GET", "/v1/workspaces", "", http.StatusInternalServerError)); got != "internal_error" {
		t.Errorf("got %s", got)
	}
}

func TestWorkspaces(t *testing.T) {
	c, _ := newClient(t)
	c.do("POST", "/v1/workspaces", `{"name":"team"}`, http.StatusCreated)
	c.do("POST", "/v1/workspaces", `{"name":"team"}`, http.StatusConflict)
	c.do("POST", "/v1/workspaces", `{"name":"a b"}`, http.StatusUnprocessableEntity)
	c.do("POST", "/v1/workspaces", `{`, http.StatusUnprocessableEntity)
	if got := names(c.do("GET", "/v1/workspaces", "", http.StatusOK)); !slices.Equal(got, []string{"default", "team"}) {
		t.Errorf("got %v", got)
	}
	c.do("GET", "/v1/workspaces/team", "", http.StatusOK)
	c.do("GET", "/v1/workspaces/none", "", http.StatusNotFound)
	c.do("POST", "/v1/workspaces/team/consumers", `{"name":"c"}`, http.StatusCreated)
	if got := c.code(c.do("DELETE", "/v1/workspaces/team", "", http.StatusConflict)); got != "not_empty" {
		t.Errorf("got %s", got)
	}
	c.do("DELETE", "/v1/workspaces/team/consumers/c", "", http.StatusNoContent)
	c.do("DELETE", "/v1/workspaces/team", "", http.StatusNoContent)
	if got := c.code(c.do("DELETE", "/v1/workspaces/default", "", http.StatusConflict)); got != "protected" {
		t.Errorf("got %s", got)
	}
}

func TestEntities(t *testing.T) {
	c, _ := newClient(t)
	const services = "/v1/workspaces/default/services"
	created := c.do("POST", services, `{"name":"orders","host":"orders.local"}`, http.StatusCreated)
	if created["id"] == "" || created["workspace"] != "default" || created["retries"] != 2.0 || created["created_at"] == nil {
		t.Errorf("%v", created)
	}
	c.do("POST", services, `{"name":"orders","host":"orders.local"}`, http.StatusConflict)
	refused := c.do("POST", services, `{"name":"x"}`, http.StatusUnprocessableEntity)
	if problems := refused["error"].(map[string]any)["problems"].([]any); len(problems) != 1 {
		t.Errorf("%v", refused)
	}
	c.do("PUT", services+"/orders", `{"name":"orders","host":"new.local"}`, http.StatusOK)
	c.do("PUT", services+"/orders", `{"name":"other","host":"new.local"}`, http.StatusUnprocessableEntity)
	c.do("PUT", services+"/orders", `{`, http.StatusUnprocessableEntity)
	c.do("PUT", "/v1/workspaces/default/routes/r", `{"name":"r","service":"none","paths":["/"]}`, http.StatusUnprocessableEntity)
	if got := c.do("GET", services+"/orders", "", http.StatusOK); got["host"] != "new.local" || got["id"] != created["id"] {
		t.Errorf("%v", got)
	}
	c.do("GET", services+"/none", "", http.StatusNotFound)
	c.do("DELETE", services+"/none", "", http.StatusNotFound)
	c.do("GET", "/v1/workspaces/none/services", "", http.StatusNotFound)
	c.do("POST", "/v1/workspaces/none/services", `{"name":"a","host":"a"}`, http.StatusNotFound)
	for _, method := range []string{"GET", "POST"} {
		c.do(method, "/v1/workspaces/default/things", "", http.StatusNotFound)
	}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		c.do(method, "/v1/workspaces/default/things/x", "", http.StatusNotFound)
	}
}

func TestProvided(t *testing.T) {
	c, _ := newClient(t)
	const path = "/v1/workspaces/default/provided"
	if document := c.do("GET", path, "", http.StatusOK); len(document["services"].([]any)) != 0 {
		t.Errorf("got %v", document)
	}
	plugin := `{"name":"llm","plugin":"llm-proxy","paths":["/llm"],"config":{"providers":[{"provider":"openai"}]}}`
	c.do("POST", "/v1/workspaces/default/plugins", plugin, http.StatusCreated)
	document := c.do("GET", path, "", http.StatusOK)
	for kind, want := range map[string]string{"services": "openai", "routes": "llm", "plugins": "llm.key-auth"} {
		item := document[kind].([]any)[0].(map[string]any)
		if item["name"] != want || item["provided_by"] != "llm" || item["workspace"] != "default" {
			t.Errorf("%s: %v", kind, item)
		}
	}
	// The collections only hold what people wrote.
	if routes := c.do("GET", "/v1/workspaces/default/routes", "", http.StatusOK); len(routes["items"].([]any)) != 0 {
		t.Errorf("got %v", routes)
	}
	c.do("GET", "/v1/workspaces/none/provided", "", http.StatusNotFound)
	broken := client{t: t, handler: handler(t, fakeStore{listError: errors.New("lost")}, nil)}
	broken.do("GET", path, "", http.StatusInternalServerError)
}

func TestPages(t *testing.T) {
	c, _ := newClient(t)
	for _, name := range []string{"a", "b", "c"} {
		c.do("POST", "/v1/workspaces/default/consumers", `{"name":"`+name+`"}`, http.StatusCreated)
	}
	first := c.do("GET", "/v1/workspaces/default/consumers?limit=2", "", http.StatusOK)
	if got := names(first); !slices.Equal(got, []string{"a", "b"}) || first["next"] != "b" {
		t.Errorf("%v", first)
	}
	last := c.do("GET", "/v1/workspaces/default/consumers?limit=2&after=b", "", http.StatusOK)
	if _, more := last["next"]; more || !slices.Equal(names(last), []string{"c"}) {
		t.Errorf("%v", last)
	}
	for _, limit := range []string{"0", "1001", "x"} {
		c.do("GET", "/v1/workspaces/default/consumers?limit="+limit, "", http.StatusBadRequest)
	}
}

func TestKeysAreShownOnce(t *testing.T) {
	c, _ := newClient(t)
	const keys = "/v1/workspaces/default/keys"
	c.do("POST", "/v1/workspaces/default/consumers", `{"name":"app"}`, http.StatusCreated)
	created := c.do("POST", keys, `{"name":"k","consumer":"app"}`, http.StatusCreated)
	if apikey.Hash(created["key"].(string)) != created["sha256"] {
		t.Error("the hash does not match the key")
	}
	if _, shown := c.do("GET", keys+"/k", "", http.StatusOK)["key"]; shown {
		t.Error("the key is shown twice")
	}
	provided := c.do("POST", keys, `{"name":"k2","consumer":"app","sha256":"`+apikey.Hash("x")+`"}`, http.StatusCreated)
	if _, shown := provided["key"]; shown {
		t.Error("a key was generated although a hash was given")
	}
	c.do("POST", keys, `[]`, http.StatusUnprocessableEntity)
}

func TestApplyConfig(t *testing.T) {
	c, _ := newClient(t)
	const path = "/v1/workspaces/default/config"
	const file = "format: soaig/v1\nservices: [{name: s, host: a.b}]\n"
	version := func() any { return c.do("GET", "/v1/snapshot", "", http.StatusOK)["version"] }

	before := version()
	planned := c.do("PUT", path+"?dry_run=true", file, http.StatusOK)
	if planned["dry_run"] != true || len(planned["changes"].([]any)) != 1 || version() != before {
		t.Errorf("%v", planned)
	}
	c.do("PUT", path, file, http.StatusOK)
	if version() == before {
		t.Error("nothing was published")
	}
	if again := c.do("PUT", path, file, http.StatusOK); len(again["changes"].([]any)) != 0 {
		t.Errorf("%v", again)
	}
	c.do("PUT", path, "format: x", http.StatusUnprocessableEntity)
	c.do("PUT", path, "format: soaig/v1\nworkspace: other\n", http.StatusUnprocessableEntity)
	c.do("PUT", path, "format: soaig/v1\nroutes: [{name: r, service: none, paths: [/]}]\n", http.StatusUnprocessableEntity)
	c.do("PUT", "/v1/workspaces/none/config", "format: soaig/v1\nworkspace: none\n", http.StatusNotFound)
}

func TestLargeBodies(t *testing.T) {
	c, _ := newClient(t)
	body := strings.Repeat(" ", 11<<20)
	c.do("PUT", "/v1/workspaces/default/config", body, http.StatusRequestEntityTooLarge)
	c.do("POST", "/v1/workspaces", body, http.StatusRequestEntityTooLarge)
	c.do("POST", "/v1/mcp/tools", body, http.StatusRequestEntityTooLarge)
	c.do("POST", "/v1/workspaces/default/keys", body, http.StatusRequestEntityTooLarge)
	c.do("PUT", "/v1/workspaces/default/keys/k", body, http.StatusRequestEntityTooLarge)
}

func TestPlugins(t *testing.T) {
	c := client{t: t, handler: handler(t, fakeStore{}, nil)}
	if got := names(c.do("GET", "/v1/plugins", "", http.StatusOK)); !slices.Contains(got, "key-auth") {
		t.Errorf("got %v", got)
	}
}

func TestConvertOpenAPI(t *testing.T) {
	c := client{t: t, handler: handler(t, nil, nil)}
	got := c.do("POST", "/v1/mcp/tools", string(api.OpenAPI), http.StatusOK)
	if tools := got["tools"].([]any); len(tools) == 0 || got["base_path"] != "/" {
		t.Errorf("got %v", got)
	}
	c.do("POST", "/v1/mcp/tools", "swagger: '2.0'", http.StatusUnprocessableEntity)
}

func TestMain(m *testing.M) { testjq.Main(m) }

func TestTryFilter(t *testing.T) {
	c := client{t: t, handler: handler(t, fakeStore{}, nil)}
	const trial = `{"filter":".a","input":"{}"}`
	c.do("POST", "/v1/filters/preview", trial, http.StatusServiceUnavailable)
	for script, status := range map[string]int{`echo '{"output":"null"}'`: http.StatusOK, "echo no": http.StatusInternalServerError} {
		c.handler = handler(t, fakeStore{filters: testjq.Program(t, script)}, nil)
		if got := c.do("POST", "/v1/filters/preview", trial, status); status == http.StatusOK && got["output"] != "null" {
			t.Errorf("got %v", got)
		}
	}
	c.do("POST", "/v1/filters/preview", `{"code":"."}`, http.StatusUnprocessableEntity)
	c.handler = handler(t, fakeStore{catalogError: errors.New("connection reset")}, nil)
	c.do("POST", "/v1/filters/preview", trial, http.StatusInternalServerError)
}

// fakeStore has a fixed fleet, and fails on demand.
type fakeStore struct {
	adminapi.Store
	nodesError, snapshotError, listError, clustersError, activitiesError, findingsError, budgetsError, bansError, countriesError, liftedError, workspacesError error
	costsError, monthsError                                                                                                                                    error

	catalogError, installedError error

	missingError error

	live                                 []store.LiveBatch
	watchError, liveError, lastLiveError error

	// filters is the program of the plugin data-mapper, which is not installed without it.
	filters []byte

	costs  []store.Cost
	months []store.CostMonth

	costBudgets      []store.CostBudget
	costBudgetsError error

	certificates      []store.HostCertificate
	certificatesError error

	fileCertificates      []store.Report
	fileCertificatesError error

	nodes                                          []store.DataPlane
	activities, findings, budgets, bans, countries []store.Report
	lifted                                         []config.SnapshotLiftedBan
	clusters                                       []store.Cluster
}

var now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (f fakeStore) Catalog(context.Context) (*config.Catalog, error) {
	if f.catalogError != nil {
		return nil, f.catalogError
	}
	catalog, err := config.NewCatalog(api.Schemas, testplugins.Folders()...)
	if err != nil || f.filters == nil {
		return catalog, err
	}
	return catalog.With(map[string]config.PluginFiles{
		"data-mapper": {Manifest: []byte("name: data-mapper"), Schema: []byte("{}"), Filters: f.filters},
	})
}

func (f fakeStore) ServedHosts(context.Context, string) ([]string, error) { return nil, nil }

func (f fakeStore) InstalledPlugins(context.Context) ([]store.InstalledPlugin, error) {
	return nil, f.installedError
}

func (f fakeStore) MissingPlugins(context.Context) (map[string][]string, error) {
	return nil, f.missingError
}

func (f fakeStore) DataPlanes(context.Context) ([]store.DataPlane, error) {
	status := json.RawMessage("{}")
	if f.nodes != nil {
		return slices.Clone(f.nodes), f.nodesError
	}
	return []store.DataPlane{
		{Name: "current", SnapshotVersion: 5, Status: status, LastSeenAt: now.Add(-time.Second)},
		{Name: "late", SnapshotVersion: 4, Status: status, LastSeenAt: now.Add(-time.Second)},
		{Name: "gone", SnapshotVersion: 5, Status: status, LastSeenAt: now.Add(-time.Minute)},
	}, f.nodesError
}

func (f fakeStore) Workspaces(context.Context) ([]store.Workspace, error) {
	return []store.Workspace{{Name: "shop"}, {Name: "bank"}}, f.workspacesError
}

func (f fakeStore) Activities(context.Context) ([]store.Report, error) {
	return f.activities, f.activitiesError
}

func (f fakeStore) Findings(context.Context) ([]store.Report, error) {
	return f.findings, f.findingsError
}

func (f fakeStore) TokenBudgets(context.Context) ([]store.Report, error) {
	return f.budgets, f.budgetsError
}

func (f fakeStore) Bans(context.Context) ([]store.Report, error) {
	return f.bans, f.bansError
}

func (f fakeStore) LiftedBans(context.Context) ([]config.SnapshotLiftedBan, error) {
	return f.lifted, f.liftedError
}

func (f fakeStore) Countries(context.Context) ([]store.Report, error) {
	return f.countries, f.countriesError
}

func (f fakeStore) KeepWatch(context.Context, store.Watch) error { return f.watchError }

func (f fakeStore) LiveRequests(context.Context, int64) ([]store.LiveBatch, error) {
	return f.live, f.liveError
}

func (f fakeStore) LastLiveRequests(context.Context) (int64, error) { return 0, f.lastLiveError }

func (f fakeStore) FileCertificates(context.Context) ([]store.Report, error) {
	return f.fileCertificates, f.fileCertificatesError
}

func (f fakeStore) Costs(_ context.Context, month, workspace string) ([]store.Cost, error) {
	if month != f.months[0].Month {
		return []store.Cost{}, f.costsError
	}
	return slices.DeleteFunc(slices.Clone(f.costs), func(c store.Cost) bool { return workspace != "" && c.Workspace != workspace }), f.costsError
}

func (f fakeStore) CostBudgets(context.Context, string, string) ([]store.CostBudget, error) {
	return slices.Clone(f.costBudgets), f.costBudgetsError
}

func (f fakeStore) CostMonths(context.Context) ([]store.CostMonth, error) {
	return f.months, f.monthsError
}

func (f fakeStore) HostCertificates(context.Context) ([]store.HostCertificate, error) {
	return slices.Clone(f.certificates), f.certificatesError
}

func (f fakeStore) Clusters(context.Context) ([]store.Cluster, error) {
	return f.clusters, f.clustersError
}

func (f fakeStore) LatestSnapshot(context.Context) (store.Snapshot, error) {
	return store.Snapshot{Version: 5}, f.snapshotError
}

func (f fakeStore) Authenticate(context.Context, string, time.Duration) (store.Caller, error) {
	return store.Caller{}, store.ErrNotFound
}

func (f fakeStore) Ping(context.Context) error { return nil }

func (f fakeStore) Workspace(context.Context, string) (store.Workspace, error) {
	return store.Workspace{}, nil
}

func (f fakeStore) List(context.Context, string, config.Kind, string, int) ([]config.Entity, error) {
	return nil, f.listError
}

func (f fakeStore) Provided(context.Context, string) ([]config.Entity, error) {
	return nil, f.listError
}

func TestDataPlanes(t *testing.T) {
	clock := func() time.Time { return now }
	c := client{t: t, handler: handler(t, fakeStore{}, clock)}
	states := map[string]any{}
	for _, item := range c.do("GET", "/v1/data-planes", "", http.StatusOK)["items"].([]any) {
		node := item.(map[string]any)
		states[node["name"].(string)] = node["state"]
	}
	for name, want := range map[string]string{"current": "healthy", "late": "outdated", "gone": "offline"} {
		if states[name] != want {
			t.Errorf("%s is %v, want %s", name, states[name], want)
		}
	}
	broken := errors.New("broken")
	for _, s := range []fakeStore{{nodesError: broken}, {snapshotError: broken}, {clustersError: broken}} {
		client{t: t, handler: handler(t, s, clock)}.do("GET", "/v1/data-planes", "", http.StatusInternalServerError)
	}
	c = client{t: t, handler: handler(t, fakeStore{snapshotError: broken, listError: broken}, clock)}
	c.do("GET", "/v1/snapshot", "", http.StatusInternalServerError)
	c.do("GET", "/v1/workspaces/default/keys", "", http.StatusInternalServerError)
}
