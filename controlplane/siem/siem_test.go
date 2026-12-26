package siem_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/siem"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

var at = time.Date(2026, 1, 1, 10, 0, 0, 500_000_000, time.UTC)

// fakeStore gives each batch until it is accepted.
type fakeStore struct {
	waiting []store.Forwarded
	added   []store.SignIn
	calls   int
	err     error
}

func (f *fakeStore) Forward(ctx context.Context, send func(context.Context, store.Forwarded) error) (bool, error) {
	f.calls++
	if len(f.waiting) == 0 || f.err != nil {
		return false, f.err
	}
	if err := send(ctx, f.waiting[0]); err != nil {
		return false, err
	}
	f.waiting = f.waiting[1:]
	return len(f.waiting) > 0, nil
}

func (f *fakeStore) AddSignIn(_ context.Context, in store.SignIn) error {
	f.added = append(f.added, in)
	return f.err
}

// product is a SIEM that keeps the requests it receives.
type product struct {
	*httptest.Server
	status  int
	headers []http.Header
	bodies  []string
}

func newProduct(t *testing.T) *product {
	t.Helper()
	p := &product{status: http.StatusOK}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.headers, p.bodies = append(p.headers, r.Header), append(p.bodies, string(body))
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(p.status)
	}))
	t.Cleanup(p.Close)
	return p
}

func newSender(t *testing.T, s *fakeStore, settings siem.Settings, log io.Writer) siem.Sender {
	t.Helper()
	receiver, err := siem.NewReceiver(settings)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(log, nil))
	return siem.Sender{Store: s, SignIns: &siem.SignIns{Store: s, Logger: logger}, Receiver: receiver, Logger: logger}
}

func everything() store.Forwarded {
	shop := "shop"
	problem := store.Problem{
		ID: 7, ProblemKey: store.ProblemKey{Kind: "cluster_down", Cluster: "shops"}, Severity: "critical", Message: "No gateway is online.", FirstSeenAt: at,
	}
	budget := store.Problem{ID: 8, ProblemKey: store.ProblemKey{Kind: "budget_nearly_used", Workspace: "shop"}, Severity: "info", Message: "Nearly used.", FirstSeenAt: at}
	attack := store.Problem{ID: 9, ProblemKey: store.ProblemKey{Kind: "attack_wave"}, Severity: "warning", Message: "Many attacks.", FirstSeenAt: at}
	return store.Forwarded{
		SignIns: []store.SignIn{{ID: 3, At: at, User: "ada", Method: "oidc", Client: "192.0.2.1"}},
		Audit: []store.AuditEntry{
			{ID: 4, At: at, Author: "ada", Action: config.ActionUpdate, Workspace: &shop, Kind: "route", Name: "orders"},
			{ID: 5, At: at, Author: "ada", Action: "restore", Kind: "user", Name: "bob"},
		},
		Problems: []store.ProblemChange{
			{ProblemEvent: store.ProblemEvent{Problem: problem, Sequence: 1, At: at}},
			{ProblemEvent: store.ProblemEvent{Problem: problem, Sequence: 2, At: at}, Closed: true},
			{ProblemEvent: store.ProblemEvent{Problem: budget, Sequence: 3, At: at}},
			{ProblemEvent: store.ProblemEvent{Problem: attack, Sequence: 4, At: at}},
		},
	}
}

func TestEvents(t *testing.T) {
	p := newProduct(t)
	sender := newSender(t, &fakeStore{waiting: []store.Forwarded{everything()}}, siem.Settings{URL: p.URL}, io.Discard)
	sender.SignIns.Failed(store.SignIn{At: at, Method: "password", Client: "192.0.2.2"}, "wrong_password")
	if err := sender.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p.headers[0].Get("Authorization") != "" || p.headers[0].Get("Content-Type") != "application/json" {
		t.Errorf("got %v", p.headers[0])
	}
	const meta = `"metadata":{"version":"1.4.0","product":{"name":"Soaig","vendor_name":"Soaig","version":"VERSION"},`
	for i, want := range [][]string{
		{
			`{"category_uid":3,"class_uid":3002,"activity_id":1,"type_uid":300201,"time":1767261600500,"severity_id":2,"status_id":2,"status_detail":"wrong_password",` + meta + `"event_code":"sign_in"},"user":{"name":"unknown"},"auth_protocol_id":99,"auth_protocol":"password","src_endpoint":{"ip":"192.0.2.2"},"service":{"name":"Soaig portal"}}`,
		},
		{
			`{"category_uid":3,"class_uid":3002,"activity_id":1,"type_uid":300201,"time":1767261600500,"severity_id":1,"status_id":1,` + meta + `"uid":"sign-in-3","event_code":"sign_in"},"user":{"name":"ada"},"auth_protocol_id":4,"auth_protocol":"oidc","src_endpoint":{"ip":"192.0.2.1"},"service":{"name":"Soaig portal"}}`,
			`{"category_uid":3,"class_uid":3004,"activity_id":3,"type_uid":300403,"time":1767261600500,"severity_id":1,"status_id":1,` + meta + `"uid":"audit-4","event_code":"change"},"actor":{"user":{"name":"ada"}},"entity":{"name":"orders","type":"route"},"unmapped":{"workspace":"shop"}}`,
			`{"category_uid":3,"class_uid":3004,"activity_id":99,"type_uid":300499,"time":1767261600500,"severity_id":1,"status_id":1,` + meta + `"uid":"audit-5","event_code":"change"},"actor":{"user":{"name":"ada"}},"entity":{"name":"bob","type":"user"}}`,
			`{"category_uid":2,"class_uid":2004,"activity_id":1,"type_uid":200401,"time":1767261600500,"severity_id":5,"status_id":1,"is_alert":true,` + meta + `"uid":"problem-7-1","event_code":"problem"},"finding_info":{"uid":"problem-7","title":"No gateway is online.","types":["cluster_down"],"created_time":1767261600500},"unmapped":{"cluster":"shops"}}`,
			`{"category_uid":2,"class_uid":2004,"activity_id":3,"type_uid":200403,"time":1767261600500,"severity_id":5,"status_id":4,` + meta + `"uid":"problem-7-2","event_code":"problem"},"finding_info":{"uid":"problem-7","title":"No gateway is online.","types":["cluster_down"],"created_time":1767261600500},"unmapped":{"cluster":"shops"}}`,
			`{"category_uid":2,"class_uid":2004,"activity_id":1,"type_uid":200401,"time":1767261600500,"severity_id":1,"status_id":1,` + meta + `"uid":"problem-8-3","event_code":"problem"},"finding_info":{"uid":"problem-8","title":"Nearly used.","types":["budget_nearly_used"],"created_time":1767261600500},"unmapped":{"workspace":"shop"}}`,
			`{"category_uid":2,"class_uid":2004,"activity_id":1,"type_uid":200401,"time":1767261600500,"severity_id":3,"status_id":1,"is_alert":true,` + meta + `"uid":"problem-9-4","event_code":"problem"},"finding_info":{"uid":"problem-9","title":"Many attacks.","types":["attack_wave"],"created_time":1767261600500}}`,
		},
	} {
		var got []json.RawMessage
		if err := json.Unmarshal([]byte(p.bodies[i]), &got); err != nil || len(got) != len(want) {
			t.Fatalf("%s, %v", p.bodies[i], err)
		}
		for j, event := range got {
			if expected := strings.ReplaceAll(want[j], "VERSION", version(t, event)); string(event) != expected {
				t.Errorf("got  %s\nwant %s", event, expected)
			}
		}
	}
}

// version reads the one of the control plane in an event.
func version(t *testing.T, event []byte) string {
	t.Helper()
	var document struct {
		Metadata struct{ Product struct{ Version string } }
	}
	if err := json.Unmarshal(event, &document); err != nil || document.Metadata.Product.Version == "" {
		t.Fatalf("no version in %s, %v", event, err)
	}
	return document.Metadata.Product.Version
}

func TestFormats(t *testing.T) {
	for name, test := range map[string]struct {
		settings      siem.Settings
		header, value string
		body          string
	}{
		"json":    {siem.Settings{Token: "x"}, "Authorization", "Bearer x", `[{"category_uid":3`},
		"scheme":  {siem.Settings{Token: "x", Scheme: "ApiKey"}, "Authorization", "ApiKey x", `[{"category_uid":3`},
		"alone":   {siem.Settings{Token: "x", Scheme: "none"}, "Authorization", "x", `[{"category_uid":3`},
		"header":  {siem.Settings{Token: "x", Header: "X-Secret"}, "X-Secret", "x", `[{"category_uid":3`},
		"splunk":  {siem.Settings{Token: "x", Format: "splunk"}, "Authorization", "Splunk x", `{"event":{"category_uid":3`},
		"datadog": {siem.Settings{Token: "x", Format: "datadog"}, "DD-API-KEY", "x", `[{"ddsource":"soaig","message":"{\"ocsf\":{\"category_uid\":3`},
	} {
		p := newProduct(t)
		test.settings.URL = p.URL
		sender := newSender(t, &fakeStore{waiting: []store.Forwarded{everything()}}, test.settings, io.Discard)
		if err := sender.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := p.headers[0].Get(test.header); got != test.value || !strings.HasPrefix(p.bodies[0], test.body) {
			t.Errorf("%s: got %q and %s", name, got, p.bodies[0])
		}
		if name == "splunk" && (strings.Count(p.bodies[0], "\n") != 7 || !strings.Contains(p.bodies[0], `"source":"soaig","sourcetype":"ocsf:soaig","time":1767261600.5}`)) {
			t.Errorf("got %s", p.bodies[0])
		}
		if name == "datadog" && !strings.Contains(p.bodies[0], `"service":"soaig","timestamp":1767261600500}`) {
			t.Errorf("got %s", p.bodies[0])
		}
	}
}

func TestSettings(t *testing.T) {
	for _, settings := range []siem.Settings{{URL: "siem.test"}, {URL: "ftp://siem.test"}, {URL: "https://"}, {URL: "https://siem.test/%zz"}, {URL: "https://siem.test", Format: "xml"}} {
		if _, err := siem.NewReceiver(settings); err == nil {
			t.Errorf("%+v is accepted", settings)
		}
	}
}

func TestNothingIsLostWhenTheProductIsDown(t *testing.T) {
	p := newProduct(t)
	s := &fakeStore{waiting: []store.Forwarded{everything(), everything()}}
	sender := newSender(t, s, siem.Settings{URL: p.URL}, io.Discard)
	sender.SignIns.Failed(store.SignIn{At: at}, "wrong_password")
	// A redirection too is a refusal: the token is not for another address.
	for _, p.status = range []int{http.StatusServiceUnavailable, http.StatusFound} {
		if err := sender.Pass(t.Context()); err == nil || s.calls != 0 {
			t.Errorf("status %d: %v", p.status, err)
		}
	}
	p.status = http.StatusOK
	if err := sender.Pass(t.Context()); err != nil || len(s.waiting) != 0 || len(p.bodies) != 5 {
		t.Errorf("%v, %d batches wait, %d requests", err, len(s.waiting), len(p.bodies))
	}
	if err := sender.Pass(t.Context()); err != nil || len(p.bodies) != 5 {
		t.Errorf("%v, %d requests", err, len(p.bodies))
	}

	p.Close()
	s.waiting = []store.Forwarded{everything()}
	if err := sender.Pass(t.Context()); err == nil || strings.Contains(err.Error(), "http://") {
		t.Errorf("the address may hold a password: %v", err)
	}
}

func TestFailuresAreBounded(t *testing.T) {
	p := newProduct(t)
	var log bytes.Buffer
	sender := newSender(t, &fakeStore{}, siem.Settings{URL: p.URL}, &log)
	for range 1002 {
		sender.SignIns.Failed(store.SignIn{At: at}, "wrong_password")
	}
	for range 2 {
		if err := sender.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.bodies) != 1 || strings.Count(p.bodies[0], "class_uid") != 1000 || strings.Count(log.String(), "count=2") != 1 {
		t.Errorf("%d requests, log %s", len(p.bodies), &log)
	}
}

func TestSignInsAreKept(t *testing.T) {
	var log bytes.Buffer
	s := &fakeStore{}
	signIns := newSender(t, s, siem.Settings{URL: "https://siem.test"}, &log).SignIns
	signIns.Succeeded(t.Context(), store.SignIn{User: "ada"})
	s.err = errors.New("database down")
	signIns.Succeeded(t.Context(), store.SignIn{User: "bob"})
	if len(s.added) != 2 || !strings.Contains(log.String(), "user=bob") || strings.Contains(log.String(), "ada") {
		t.Errorf("%v, %s", s.added, &log)
	}

	var nobody *siem.SignIns
	nobody.Succeeded(t.Context(), store.SignIn{})
	nobody.Failed(store.SignIn{}, "wrong_password")
}

// repairedStore fails six times, and keeps when it was called.
type repairedStore struct{ calls []time.Time }

func (r *repairedStore) Forward(context.Context, func(context.Context, store.Forwarded) error) (bool, error) {
	r.calls = append(r.calls, time.Now())
	if len(r.calls) <= 6 {
		return false, errors.New("database down")
	}
	return false, nil
}

func TestRunWaitsLongerWhenItFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		s := &repairedStore{}
		sender := newSender(t, &fakeStore{}, siem.Settings{URL: "https://siem.test"}, &log)
		sender.Store = s
		ctx, stop := context.WithTimeout(t.Context(), 261*time.Second)
		defer stop()
		last := time.Now()
		sender.Run(ctx)
		var waits []time.Duration
		for _, call := range s.calls {
			waits = append(waits, call.Sub(last)/time.Second)
			last = call
		}
		if want := []time.Duration{5, 10, 20, 40, 60, 60, 60, 5}; !slices.Equal(waits, want) {
			t.Errorf("waited %d seconds, want %d", waits, want)
		}
		if strings.Count(log.String(), "database down") != 6 {
			t.Errorf("log %s", &log)
		}
	})
}
