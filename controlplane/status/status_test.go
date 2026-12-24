package status_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/status"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// now is 12:00 in Paris.
var now = time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

const hour, day = time.Hour, 24 * time.Hour

// fakeStore knows one workspace, watched for 31 days unless said otherwise.
type fakeStore struct {
	page     store.StatusPage
	services []config.Entity
	failures []store.Problem
	silent   []store.Problem
	nodes    []store.DataPlane
	watched  time.Duration
	broken   string
	loads    int
	// onLoad runs while the pages are read, if it is set.
	onLoad func()
}

var errBroken = errors.New("secret detail")

func (f *fakeStore) failure(call string) error {
	if f.broken == call {
		return errBroken
	}
	return nil
}

func (f *fakeStore) StatusPages(context.Context) ([]store.StatusPage, error) {
	f.loads++
	if f.onLoad != nil {
		f.onLoad()
	}
	return []store.StatusPage{f.page}, f.failure("pages")
}

func (f *fakeStore) List(context.Context, string, config.Kind, string, int) ([]config.Entity, error) {
	return f.services, f.failure("services")
}

func (f *fakeStore) Clusters(context.Context) ([]store.Cluster, error) {
	return []store.Cluster{
		{Name: "eu", SnapshotCluster: config.SnapshotCluster{Workspaces: []string{"shop"}}},
		{Name: "us", SnapshotCluster: config.SnapshotCluster{Workspaces: []string{"shop"}}},
		{Name: "bank", SnapshotCluster: config.SnapshotCluster{Workspaces: []string{"bank"}}},
	}, f.failure("clusters")
}

func (f *fakeStore) DataPlanes(context.Context) ([]store.DataPlane, error) {
	return f.nodes, f.failure("nodes")
}

func (f *fakeStore) ProblemsSince(_ context.Context, kind, workspace string, _ time.Time) ([]store.Problem, error) {
	if kind == monitoring.ServiceFailing && workspace == "shop" {
		return f.failures, f.failure("failures")
	}
	return f.silent, f.failure("silent")
}

func (f *fakeStore) WatchedHours(context.Context) ([]time.Time, error) {
	var hours []time.Time
	for at := now.Add(-f.watched).Truncate(hour); !at.After(now); at = at.Add(hour) {
		hours = append(hours, at)
	}
	return hours, f.failure("hours")
}

func aService(name, spec string) config.Entity {
	return config.Entity{Name: name, Spec: json.RawMessage(spec), CreatedAt: now.Add(-365 * day)}
}

// lasted is a problem that began so long ago. It is still there when it has no length.
func lasted(cluster, object string, ago, length time.Duration) store.Problem {
	p := store.Problem{ProblemKey: store.ProblemKey{Cluster: cluster, Object: object}, FirstSeenAt: now.Add(-ago), LastSeenAt: now}
	if length > 0 {
		p.LastSeenAt = p.FirstSeenAt.Add(length)
		closed := p.LastSeenAt.Add(3 * time.Minute)
		p.ClosedAt = &closed
	}
	return p
}

func shop() *fakeStore {
	return &fakeStore{
		watched: 31 * day, nodes: []store.DataPlane{{Name: "g1", Cluster: "eu"}, {Name: "g2", Cluster: "eu"}, {Name: "g3", Cluster: "bank"}},
		services: []config.Entity{aService("orders", `{}`), aService("carts", `{"enabled":true}`), aService("private", `{}`)},
		page: store.StatusPage{Workspace: "shop", Token: "link", Title: "The <Shop>", TimeZone: "Europe/Paris", Services: []store.PublicService{
			{Service: "orders", Name: "Payment"}, {Service: "carts", Name: "Cart"}, {Service: "deleted", Name: "Old"},
		}},
	}
}

func handler(f *fakeStore) http.Handler {
	return status.New(f, func() time.Time { return now }, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func get(h http.Handler, path, language string) *httptest.ResponseRecorder {
	request := httptest.NewRequest("GET", path, nil)
	request.Header.Set("Accept-Language", language)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

var tags = regexp.MustCompile(`(?s)<head>.*</head>|<[^>]*>`)

// read returns the text of the page, on one line, and its source.
func read(t *testing.T, f *fakeStore, language string) (text, source string) {
	t.Helper()
	response := get(handler(f), "/status/link", language)
	if response.Code != http.StatusOK {
		t.Fatalf("got %d: %s", response.Code, response.Body)
	}
	source = response.Body.String()
	return strings.Join(strings.Fields(tags.ReplaceAllString(source, " ")), " "), source
}

func want(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q is missing: %s", part, text)
		}
	}
}

func TestEverythingWorks(t *testing.T) {
	text, source := read(t, shop(), "en-US,fr;q=0.5")
	want(t, text, "The &lt;Shop&gt; Service status All services work. Updated at 12:00.", "Payment Operational 100 %", "Cart Operational 100 %",
		"17 May Today", "None in the last 30 days.", "Times: Europe/Paris.")
	if strings.Contains(source, "Old") || strings.Contains(source, "private") || strings.Contains(source, "orders") {
		t.Errorf("the page says too much: %s", source)
	}
	if strings.Count(source, `class="ok" title=`) != 60 {
		t.Errorf("%s", source)
	}
}

func TestOutages(t *testing.T) {
	f := shop()
	f.failures = []store.Problem{
		lasted("", "orders", 10*day, 2*hour), lasted("", "orders", 5*day, 30*time.Second), lasted("", "orders", 14*time.Minute, 0),
		lasted("", "carts", 3*day, 20*time.Minute), lasted("", "private", hour, 0),
	}
	text, source := read(t, f, "fr-FR")
	want(t, text, "Le service Payment est en panne. Depuis 14 min. L&#39;autre service fonctionne. Mis à jour à 12:00.",
		"Payment En panne 99,68 %", "Cart Opérationnel 99,95 %",
		"Payment en cours 15 juin, depuis 11:46 Cart 12 juin, de 12:00 à 12:20, 20 min Payment 10 juin, de 12:00 à 12:00, moins d&#39;une minute Payment 5 juin, de 12:00 à 14:00, 2 h 00 min")
	want(t, source, `class="down" title="5 juin, 2 h 00 min d&#39;interruption"`, `class="part" title="15 juin, 14 min d&#39;interruption"`,
		`aria-label="12 juin, 20 min d&#39;interruption"`)

	f.failures = append(f.failures, lasted("", "carts", time.Minute, 0))
	text, _ = read(t, f, "")
	want(t, text, "2 services are down. Updated at")
}

func TestAnOutageAfterTheClock(t *testing.T) {
	f := shop()
	f.failures = []store.Problem{lasted("eu", "orders", -8*time.Second, 0)}
	text, _ := read(t, f, "en")
	want(t, text, "Payment", "The other service works.")
}

func TestOtherServices(t *testing.T) {
	f := shop()
	f.page.Services = append(f.page.Services, store.PublicService{Service: "private", Name: "Account"})
	f.failures = []store.Problem{lasted("", "orders", 2*hour, 0)}
	text, _ := read(t, f, "en")
	want(t, text, "The service Payment is down. For 2 h 00 min. The 2 other services work.")

	f.services[1].Spec = json.RawMessage(`{"enabled":false}`)
	text, _ = read(t, f, "en")
	want(t, text, "For 2 h 00 min. Updated", "Cart Stopped")
	f.failures = nil
	text, _ = read(t, f, "en")
	want(t, text, "No known outage.")
}

// The gateways may serve while the control plane does not see them: the page does not
// say that all is well, nor that all is down.
func TestSilentGateways(t *testing.T) {
	f := shop()
	f.silent = []store.Problem{lasted("eu", "", 3*hour, 0), lasted("bank", "", 20*day, 10*day)}
	text, _ := read(t, f, "en")
	want(t, text, "The state of the services is unknown.", "Payment Unknown 100 %")

	f.nodes = append(f.nodes, store.DataPlane{Name: "g4", Cluster: "us"}, store.DataPlane{Name: "g5"})
	text, _ = read(t, f, "en")
	want(t, text, "All services work.")

	f.nodes = nil // no gateway for the workspace
	text, source := read(t, f, "en")
	want(t, text, "The state of the services is unknown.", "Payment Unknown –")
	if strings.Count(source, "no data") != 60 {
		t.Errorf("%s", source)
	}
}

func TestWhatNobodyWatched(t *testing.T) {
	f := shop()
	f.watched = 2 * day
	f.services[1].CreatedAt = now.Add(-hour)
	f.failures = []store.Problem{lasted("", "orders", 12*hour, 6*hour)}
	text, source := read(t, f, "en")
	want(t, text, "Payment Operational 87.50 %")
	if strings.Count(source, `class="none"`) != 27+29 {
		t.Errorf("%d days without data", strings.Count(source, `class="none"`))
	}
}

func TestManyIncidents(t *testing.T) {
	f := shop()
	for i := range 40 {
		f.failures = append(f.failures, lasted("", "orders", time.Duration(i+1)*hour, time.Minute))
	}
	f.page.TimeZone = "Not/Known"
	text, source := read(t, f, "en")
	want(t, text, "Times: UTC.")
	if strings.Count(source, "<article>") != 20 {
		t.Errorf("%s", source)
	}
}

func TestAnswers(t *testing.T) {
	f := shop()
	h := handler(f)
	for path, code := range map[string]int{
		"/status/link": 200, "/status/style.css": 200, "/status/other": 404, "/status/": 404, "/status/page.html": 404, "/status/link/more": 404,
	} {
		response := get(h, path, "en")
		if response.Code != code || !strings.Contains(response.Header().Get("Content-Security-Policy"), "default-src 'none'") || response.Header().Get("X-Robots-Tag") != "noindex" {
			t.Errorf("%s: %d, %v", path, response.Code, response.Header())
		}
	}
	if f.loads != 1 {
		t.Errorf("the public reached the database %d times", f.loads)
	}
}

func TestWithoutDatabase(t *testing.T) {
	for _, call := range []string{"pages", "services", "clusters", "nodes", "failures", "silent", "hours"} {
		f := shop()
		f.broken = call
		response := get(handler(f), "/status/link", "en")
		if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "secret") {
			t.Errorf("%s: %d %s", call, response.Code, response.Body)
		}
	}
}

func TestSlowDatabaseIsNotReadByEachReader(t *testing.T) {
	f, clock := shop(), now
	f.broken = "pages"
	f.onLoad = func() { clock = clock.Add(10 * time.Second) } // until the timeout
	h := status.New(f, func() time.Time { return clock }, slog.New(slog.DiscardHandler))
	for _, path := range []string{"/status/link", "/status/other", "/status/link"} {
		if response := get(h, path, "en"); response.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: got %d", path, response.Code)
		}
	}
	if f.loads != 1 {
		t.Errorf("the public reached the database %d times", f.loads)
	}

	f.broken = ""
	clock = clock.Add(10 * time.Second)
	if response := get(h, "/status/link", "en"); response.Code != http.StatusOK || f.loads != 2 {
		t.Errorf("got %d after %d loads", response.Code, f.loads)
	}
}
