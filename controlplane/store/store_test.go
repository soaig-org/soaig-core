package store_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/settings"
	"github.com/soaig-org/soaig-core/internal/testdb"
	"github.com/soaig-org/soaig-core/internal/testplugins"
)

var public, private, _ = ed25519.GenerateKey(nil)

func open(t *testing.T, url string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), url, catalog(t), pki.SigningKeys{private})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestSigningKeyRotation(t *testing.T) {
	url := testdb.New(t)
	open(t, url)
	_, fresh, _ := ed25519.GenerateKey(nil)
	next := pki.SigningKeys{fresh}
	signedBy := func(signer, want pki.SigningKeys) {
		t.Helper()
		s, err := store.Open(t.Context(), url, catalog(t), signer)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if latest, err := s.LatestSnapshot(t.Context()); err != nil || latest.Version != 1 || !want.Current(latest.Body, latest.Signature) {
			t.Errorf("version %d, %v", latest.Version, err)
		}
	}
	// What a key that is not known signed stays refused.
	signedBy(next, pki.SigningKeys{private})
	signedBy(pki.SigningKeys{fresh, private}, next)
	signedBy(next, next)
}

func catalog(t *testing.T) *config.Catalog {
	t.Helper()
	c, err := config.NewCatalog(api.Schemas, testplugins.Folders()...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func entity(t *testing.T, workspace string, kind config.Kind, document string) config.Entity {
	t.Helper()
	name, spec, err := catalog(t).Normalize(kind, []byte(document))
	if err != nil {
		t.Fatal(err)
	}
	return config.Entity{Workspace: workspace, Kind: kind, Name: name, Spec: spec}
}

func service(t *testing.T, name, host string) config.Entity {
	return entity(t, "default", config.KindService, `{"name":"`+name+`","host":"`+host+`"}`)
}

func latest(t *testing.T, s *store.Store) (store.Snapshot, config.Snapshot) {
	t.Helper()
	snapshot, err := s.LatestSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(public, snapshot.Body, snapshot.Signature) {
		t.Error("the signature is not valid")
	}
	var body config.Snapshot
	if err := json.Unmarshal(snapshot.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Version != snapshot.Version {
		t.Errorf("the body says %d, the row %d", body.Version, snapshot.Version)
	}
	return snapshot, body
}

func TestOpen(t *testing.T) {
	url := testdb.New(t)
	first := open(t, url)
	before, body := latest(t, first)
	if len(body.Routes) != 0 {
		t.Error("the first snapshot must be empty")
	}
	if safe, err := first.SafeDefaults(t.Context()); err != nil || !safe {
		t.Errorf("%v, %v", safe, err)
	}
	// A restart, or a second instance, changes nothing.
	if after, _ := latest(t, open(t, url)); after.Version != before.Version {
		t.Errorf("version %d became %d", before.Version, after.Version)
	}
	if err := first.Ping(t.Context()); err != nil {
		t.Error(err)
	}

	if _, err := store.Open(t.Context(), "postgres://x:y@127.0.0.1:1/none", catalog(t), pki.SigningKeys{private}); err == nil {
		t.Error("an unreachable database is accepted")
	}
	if _, err := store.Open(t.Context(), "::", catalog(t), pki.SigningKeys{private}); err == nil {
		t.Error("an invalid address is accepted")
	}
}

func TestInstancesStartTogether(t *testing.T) {
	url := testdb.New(t)
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			s, err := store.Open(t.Context(), url, catalog(t), pki.SigningKeys{private})
			if err != nil {
				t.Error(err)
				return
			}
			s.Close()
		})
	}
	group.Wait()
}

func TestWorkspaces(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	if _, err := s.CreateWorkspace(ctx, "team", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWorkspace(ctx, "team", store.Settings{}); !errors.Is(err, store.ErrConflict) {
		t.Errorf("got %v", err)
	}
	list, err := s.Workspaces(ctx)
	if err != nil || len(list) != 2 || list[1].Name != "team" {
		t.Errorf("%+v, %v", list, err)
	}
	if w, err := s.Workspace(ctx, "team"); err != nil || w.CreatedAt.IsZero() {
		t.Errorf("%+v, %v", w, err)
	}
	if _, err := s.Create(ctx, entity(t, "team", config.KindConsumer, `{"name":"c"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorkspace(ctx, "team"); !errors.Is(err, store.ErrNotEmpty) {
		t.Errorf("got %v", err)
	}
	if err := s.Delete(ctx, "team", config.KindConsumer, "c"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorkspace(ctx, "team"); err != nil {
		t.Error(err)
	}
	if err := s.DeleteWorkspace(ctx, "team"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if _, err := s.Workspace(ctx, "team"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if _, err := s.Create(ctx, entity(t, "team", config.KindConsumer, `{"name":"c"}`)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestEntities(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	created, err := s.Create(ctx, service(t, "b", "b.local"))
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.CreatedAt.IsZero() {
		t.Errorf("%+v", created)
	}
	if _, err := s.Create(ctx, service(t, "b", "b.local")); !errors.Is(err, store.ErrConflict) {
		t.Errorf("got %v", err)
	}
	updated, err := s.Put(ctx, service(t, "b", "new.local"))
	if err != nil || updated.ID != created.ID || updated.UpdatedAt.Before(created.UpdatedAt) {
		t.Errorf("%+v, %v", updated, err)
	}
	for _, name := range []string{"C", "a"} {
		if _, err := s.Put(ctx, service(t, name, "x")); err != nil {
			t.Fatal(err)
		}
	}
	for _, ref := range []string{"b", created.ID} {
		if got, err := s.Get(ctx, "default", config.KindService, ref); err != nil || !strings.Contains(string(got.Spec), "new.local") {
			t.Errorf("%s: %s, %v", ref, got.Spec, err)
		}
	}
	if _, err := s.Get(ctx, "default", config.KindRoute, "b"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}

	names := func(after string, limit int) []string {
		list, err := s.List(ctx, "default", config.KindService, after, limit)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range list {
			names = append(names, e.Name)
		}
		return names
	}
	if got := append(names("", 2), names("a", 2)...); !slices.Equal(got, []string{"C", "a", "b"}) {
		t.Errorf("pages: %v", got)
	}

	if err := s.Delete(ctx, "default", config.KindService, "a"); err != nil {
		t.Error(err)
	}
	if err := s.Delete(ctx, "default", config.KindService, "a"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if _, body := latest(t, s); len(body.Services) != 2 {
		t.Errorf("%d services in the snapshot", len(body.Services))
	}
}

func TestInvalidStateIsNeverCommitted(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	route := entity(t, "default", config.KindRoute, `{"name":"r","service":"s","paths":["/"]}`)
	before, _ := latest(t, s)

	var invalid *config.ValidationError
	if _, err := s.Create(ctx, route); !errors.As(err, &invalid) {
		t.Errorf("got %v", err)
	}
	if after, _ := latest(t, s); after.Version != before.Version {
		t.Error("a refused change published a snapshot")
	}
	if _, err := s.Get(ctx, "default", config.KindRoute, "r"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}

	if _, err := s.Create(ctx, service(t, "s", "x")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, route); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "default", config.KindService, "s"); !errors.As(err, &invalid) {
		t.Errorf("a service in use was deleted: %v", err)
	}
}

func TestApply(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	declaration := &config.Declaration{Workspace: "default", Entities: map[config.Kind][]config.Entity{
		config.KindService: {service(t, "s", "x")},
	}}
	before, _ := latest(t, s)
	changes, err := s.Apply(ctx, declaration, true)
	if err != nil || len(changes) != 1 {
		t.Fatalf("%+v, %v", changes, err)
	}
	if after, body := latest(t, s); after.Version != before.Version || len(body.Services) != 0 {
		t.Error("a dry run changed something")
	}
	if _, err := s.Apply(ctx, declaration, false); err != nil {
		t.Fatal(err)
	}
	applied, body := latest(t, s)
	if len(body.Services) != 1 {
		t.Error("nothing was applied")
	}
	if changes, err := s.Apply(ctx, declaration, false); err != nil || len(changes) != 0 {
		t.Errorf("%+v, %v", changes, err)
	}
	if again, _ := latest(t, s); again.Version != applied.Version {
		t.Error("applying the same state twice must not publish")
	}
}

// The gateways only receive what changes something for them.
func TestNotesPublishNothing(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	documents := map[config.Kind]string{
		config.KindService:  `{"name":"orders","host":"orders.test"%s}`,
		config.KindRoute:    `{"name":"orders","service":"orders","paths":["/orders"]%s}`,
		config.KindConsumer: `{"name":"orders"%s}`,
	}
	kinds := []config.Kind{config.KindService, config.KindRoute, config.KindConsumer}
	put := func(kind config.Kind, more string) {
		t.Helper()
		if _, err := s.Put(ctx, entity(t, "default", kind, fmt.Sprintf(documents[kind], more))); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range kinds {
		put(kind, "")
	}
	before, _ := latest(t, s)
	for _, kind := range kinds {
		put(kind, `,"notes":"Ask Ada.\nThen Grace."`)
		if saved, err := s.Get(ctx, "default", kind, "orders"); err != nil || !strings.Contains(string(saved.Spec), "Then Grace.") {
			t.Errorf("%s: %s, %v", kind, saved.Spec, err)
		}
	}
	after, _ := latest(t, s)
	if after.Version != before.Version {
		t.Errorf("version %d after %d: the gateways do not read the notes", after.Version, before.Version)
	}
	if entries, err := s.Audit(ctx, store.AuditFilter{Limit: 10}); err != nil || len(entries) != 2*len(kinds) {
		t.Errorf("%d changes in the audit log, %v", len(entries), err)
	}

	put(config.KindRoute, `,"notes":"Ask Ada.","priority":1`)
	changed, _ := latest(t, s)
	if changed.Version == before.Version || strings.Contains(string(changed.Body), "Ada") {
		t.Errorf("version %d: %s", changed.Version, changed.Body)
	}
}

func TestConcurrentWritesAreSerialized(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	var group sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for range 8 {
		group.Go(func() {
			_, err := s.Create(ctx, service(t, "same", "x"))
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				created++
			} else if !errors.Is(err, store.ErrConflict) {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if created != 1 {
		t.Errorf("created %d times", created)
	}
}

func TestListen(t *testing.T) {
	url := testdb.New(t)
	s, other := open(t, url), open(t, url)
	ctx, cancel := context.WithCancel(t.Context())
	notified := make(chan struct{}, 10)
	done := make(chan error)
	go func() { done <- s.Listen(ctx, func() { notified <- struct{}{} }) }()
	wait := func() {
		t.Helper()
		select {
		case <-notified:
		case <-time.After(5 * time.Second):
			t.Fatal("no notification")
		}
	}
	wait()
	if _, err := other.Create(ctx, service(t, "s", "x")); err != nil {
		t.Fatal(err)
	}
	wait()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestDataPlanes(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	for _, node := range []store.DataPlane{
		{Name: "b", AgentVersion: "1", ReportPeriod: time.Minute},
		{Name: "a", SnapshotVersion: 2, Status: json.RawMessage(`{"workers":4}`), LastError: "oops"},
		{Name: "a", SnapshotVersion: 3, Status: json.RawMessage(`{"workers":8}`), CertificateStartsAt: new(time.Unix(30, 0)), CertificateExpiresAt: new(time.Unix(60, 0)), ReplacedCertificateExpiresAt: new(time.Unix(40, 0))},
	} {
		if err := s.SaveDataPlane(ctx, node); err != nil {
			t.Fatal(err)
		}
	}
	nodes, err := s.DataPlanes(ctx)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("%+v, %v", nodes, err)
	}
	if a := nodes[0]; a.SnapshotVersion != 3 || a.LastError != "" || !strings.Contains(string(a.Status), "8") || a.LastSeenAt.IsZero() {
		t.Errorf("%+v", a)
	}
	start, end := nodes[0].CertificateStartsAt, nodes[0].CertificateExpiresAt
	if start == nil || start.Unix() != 30 || end == nil || end.Unix() != 60 || nodes[1].CertificateStartsAt != nil || nodes[1].CertificateExpiresAt != nil {
		t.Errorf("%v, %v, %+v", start, end, nodes[1])
	}
	if replaced := nodes[0].ReplacedCertificateExpiresAt; replaced == nil || replaced.Unix() != 40 || nodes[1].ReplacedCertificateExpiresAt != nil {
		t.Errorf("%v, %+v", replaced, nodes[1])
	}
	if nodes[0].ReportPeriod != 0 || nodes[1].ReportPeriod != time.Minute {
		t.Errorf("%v, %v", nodes[0].ReportPeriod, nodes[1].ReportPeriod)
	}
	if string(nodes[1].Status) != "{}" {
		t.Errorf("%s", nodes[1].Status)
	}
}

func TestGatewaySettings(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	list := []settings.Setting{{Name: "SOAIG_WORKERS", Value: "4", Default: "auto", Changed: true}}
	for _, node := range []store.DataPlane{{Name: "b", Cluster: "shop", Settings: list}, {Name: "a", Settings: list}, {Name: "a"}} {
		if err := s.SaveDataPlane(ctx, node); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GatewaySettings(ctx)
	// "a" came back with an older version, which does not tell them.
	want := []store.GatewaySettings{{Name: "a"}, {Name: "b", Cluster: "shop", Settings: list}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestReports(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	for _, node := range []store.DataPlane{
		{Name: "a", Cluster: "shop", ReportPeriod: time.Minute, Status: json.RawMessage(`{"workers":4,"activity":{"services":[],"findings":{"counts":[]},"budgets":[{"used":1}],"bans":[{"bans":2}],"countries":[{"country":"FR"}],"certificates":[{"host":"a"}]}}`)},
		{Name: "b", Status: json.RawMessage(`{"activity":{"services":[]}}`)},
		{Name: "older-version", Status: json.RawMessage(`{"workers":4}`)},
	} {
		if err := s.SaveDataPlane(ctx, node); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Activities(ctx)
	if err != nil || len(got) != 2 || got[0].Cluster != "shop" || string(got[0].Content) != `{"services": []}` || got[0].LastSeenAt.IsZero() || got[0].ReportPeriod != time.Minute {
		t.Errorf("%+v, %v", got, err)
	}
	got, err = s.Findings(ctx)
	if err != nil || len(got) != 1 || got[0].Cluster != "shop" || string(got[0].Content) != `{"counts": []}` {
		t.Errorf("%+v, %v", got, err)
	}
	got, err = s.TokenBudgets(ctx)
	if err != nil || len(got) != 1 || got[0].Cluster != "shop" || string(got[0].Content) != `[{"used": 1}]` {
		t.Errorf("%+v, %v", got, err)
	}
	got, err = s.Bans(ctx)
	if err != nil || len(got) != 1 || got[0].Cluster != "shop" || string(got[0].Content) != `[{"bans": 2}]` {
		t.Errorf("%+v, %v", got, err)
	}
	got, err = s.Countries(ctx)
	if err != nil || len(got) != 1 || got[0].Cluster != "shop" || string(got[0].Content) != `[{"country": "FR"}]` {
		t.Errorf("%+v, %v", got, err)
	}
	got, err = s.FileCertificates(ctx)
	if err != nil || len(got) != 1 || got[0].Cluster != "shop" || string(got[0].Content) != `[{"host": "a"}]` {
		t.Errorf("%+v, %v", got, err)
	}
	nodes, err := s.DataPlanes(ctx)
	if err != nil || strings.Contains(string(nodes[0].Status), "activity") {
		t.Errorf("the list of the gateways shows %s, %v", nodes[0].Status, err)
	}
}

func TestOldSnapshotsAreRemoved(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "INSERT INTO snapshots (version, body, signature) SELECT -n, '', '' FROM generate_series(1, 200) n"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, service(t, "s", "x")); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM snapshots").Scan(&count); err != nil || count != 100 {
		t.Errorf("%d snapshots, %v", count, err)
	}
}

// Every operation reports a lost database instead of a wrong answer.
func TestLostDatabase(t *testing.T) {
	s := open(t, testdb.New(t))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	calls := map[string]func() error{
		"Ping":             func() error { return s.Ping(ctx) },
		"Workspaces":       func() error { _, err := s.Workspaces(ctx); return err },
		"Workspace":        func() error { _, err := s.Workspace(ctx, "default"); return err },
		"CreateWorkspace":  func() error { _, err := s.CreateWorkspace(ctx, "x", store.Settings{}); return err },
		"UpdateWorkspace":  func() error { _, err := s.UpdateWorkspace(ctx, "x", func(*store.Settings) {}); return err },
		"DeleteWorkspace":  func() error { return s.DeleteWorkspace(ctx, "x") },
		"List":             func() error { _, err := s.List(ctx, "default", config.KindKey, "", 1); return err },
		"Get":              func() error { _, err := s.Get(ctx, "default", config.KindKey, "x"); return err },
		"Create":           func() error { _, err := s.Create(ctx, service(t, "s", "x")); return err },
		"LatestSnapshot":   func() error { _, err := s.LatestSnapshot(ctx); return err },
		"Listen":           func() error { return s.Listen(ctx, func() {}) },
		"SaveDataPlane":    func() error { return s.SaveDataPlane(ctx, store.DataPlane{Name: "a"}) },
		"GatewaySettings":  func() error { _, err := s.GatewaySettings(ctx); return err },
		"Activities":       func() error { _, err := s.Activities(ctx); return err },
		"Findings":         func() error { _, err := s.Findings(ctx); return err },
		"Countries":        func() error { _, err := s.Countries(ctx); return err },
		"FileCertificates": func() error { _, err := s.FileCertificates(ctx); return err },
		"TokenBudgets":     func() error { _, err := s.TokenBudgets(ctx); return err },
		"Bans":             func() error { _, err := s.Bans(ctx); return err },
		"LiftedBans":       func() error { _, err := s.LiftedBans(ctx); return err },
		"LiftBan":          func() error { return s.LiftBan(ctx, "default", "192.0.2.1") },
		"SaveCosts":        func() error { return s.SaveCosts(ctx, store.CostReport{}) },
		"KeepWatch":        func() error { return s.KeepWatch(ctx, store.Watch{}) },
		"Watches":          func() error { _, err := s.Watches(ctx); return err },
		"AddLive":          func() error { return s.AddLiveRequests(ctx, store.LiveBatch{}) },
		"LiveRequests":     func() error { _, err := s.LiveRequests(ctx, 0); return err },
		"LastLive":         func() error { _, err := s.LastLiveRequests(ctx); return err },
		"ForgetLive":       func() error { return s.ForgetLiveRequests(ctx) },
		"Costs":            func() error { _, err := s.Costs(ctx, "2026-12", ""); return err },
		"CostMonths":       func() error { _, err := s.CostMonths(ctx); return err },
		"ForgetCosts":      func() error { return s.ForgetCostReports(ctx) },
		"DataPlanes":       func() error { _, err := s.DataPlanes(ctx); return err },
		"Users":            func() error { _, err := s.Users(ctx, "", 1); return err },
		"User":             func() error { _, err := s.User(ctx, "x"); return err },
		"Credentials":      func() error { _, err := s.Credentials(ctx, "x"); return err },
		"CreateUser":       func() error { _, err := s.CreateUser(ctx, "x", store.Profile{}, store.Rights{}, ""); return err },
		"UpdateUser":       func() error { _, err := s.UpdateUser(ctx, "x", store.ProfileUpdate{}, store.Rights{}, ""); return err },
		"ChangePassword":   func() error { return s.ChangePassword(ctx, "x", "", "") },
		"DeleteUser":       func() error { return s.DeleteUser(ctx, "x") },
		"Authenticate":     func() error { _, err := s.Authenticate(ctx, "x", 0); return err },
		"OpenSession":      func() error { return s.OpenSession(ctx, "x", "h", time.Now()) },
		"CloseSession":     func() error { return s.CloseSession(ctx, "h") },
		"Tokens":           func() error { _, err := s.Tokens(ctx, "x"); return err },
		"CreateToken":      func() error { _, err := s.CreateToken(ctx, "x", "h", store.Token{Name: "t"}); return err },
		"DeleteToken":      func() error { return s.DeleteToken(ctx, "x", "t") },
		"Clusters":         func() error { _, err := s.Clusters(ctx); return err },
		"Cluster":          func() error { _, err := s.Cluster(ctx, "x"); return err },
		"RegisterCluster":  func() error { return s.RegisterCluster(ctx, "x") },
		"PutCluster":       func() error { _, err := s.PutCluster(ctx, "x", config.SnapshotCluster{}); return err },
		"DeleteCluster":    func() error { return s.DeleteCluster(ctx, "x") },
		"SaveProblems":     func() error { return s.SaveProblems(ctx, nil) },
		"Problems":         func() error { _, err := s.Problems(ctx, true); return err },
		"ProblemEvents":    func() error { _, err := s.ProblemEvents(ctx, true, 0, time.Now(), 1); return err },
		"Alerts":           func() error { _, err := s.Alerts(ctx, "x"); return err },
		"PutAlerts":        func() error { return s.PutAlerts(ctx, store.Alerts{}, nil) },
		"WriteEmails":      func() error { return s.WriteEmails(ctx, nil) },
		"TakeEmail":        func() error { _, err := s.TakeEmail(ctx); return err },
		"StatusPages":      func() error { _, err := s.StatusPages(ctx); return err },
		"StatusPage":       func() error { _, err := s.StatusPage(ctx, "x"); return err },
		"PutStatusPage":    func() error { _, err := s.PutStatusPage(ctx, store.StatusPage{}); return err },
		"DeleteStatusPage": func() error { return s.DeleteStatusPage(ctx, "x") },
		"ProblemsSince":    func() error { _, err := s.ProblemsSince(ctx, "x", "", time.Now()); return err },
		"WatchedHours":     func() error { _, err := s.WatchedHours(ctx); return err },
		"DeleteEmail":      func() error { return s.DeleteEmail(ctx, 1) },
		"LastProblemEvent": func() error { _, err := s.LastProblemEvent(ctx); return err },
		"Audit":            func() error { _, err := s.Audit(ctx, store.AuditFilter{Limit: 1}); return err },
	}
	for name, call := range calls {
		if err := call(); err == nil || errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func execute(t *testing.T, url, statement string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	if _, err := conn.Exec(t.Context(), statement); err != nil {
		t.Fatal(err)
	}
}

// number returns the only value of a query.
func number(t *testing.T, url, query string) int {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	var value int
	if err := conn.QueryRow(t.Context(), query).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestFailedMigrations(t *testing.T) {
	for name, statement := range map[string]string{
		"a script fails":             "CREATE TABLE workspaces (x int)",
		"the scripts are not listed": "CREATE VIEW schema_migrations AS SELECT 1 AS x",
	} {
		url := testdb.New(t)
		execute(t, url, statement)
		if _, err := store.Open(t.Context(), url, catalog(t), pki.SigningKeys{private}); err == nil || !strings.Contains(err.Error(), "migrating the database") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// Whatever step of a write fails, nothing is kept.
func TestWritesAreAtomic(t *testing.T) {
	for name, statement := range map[string]string{
		"reading the entities": "ALTER TABLE entities RENAME COLUMN spec TO other",
		"saving an entity":     "ALTER TABLE entities ADD CHECK (name <> 's')",
		"taking a version":     "DROP SEQUENCE snapshot_version CASCADE",
		"recording the change": "DROP TABLE audit_log",
		"listing the clusters": "ALTER TABLE clusters RENAME TO other",
		"publishing":           "ALTER TABLE snapshots ADD CHECK (version < 2)",
	} {
		url := testdb.New(t)
		s := open(t, url)
		execute(t, url, statement)
		if _, err := s.Create(t.Context(), service(t, "s", "x")); err == nil {
			t.Errorf("%s: no error", name)
		}
		execute(t, url, "DO $$ BEGIN ASSERT NOT EXISTS (SELECT FROM entities); END $$")
	}
}

func TestForgetEphemeral(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	for _, node := range []store.DataPlane{{Name: "machine"}, {Name: "old-pod", Ephemeral: true}, {Name: "pod", Ephemeral: true}} {
		if err := s.SaveDataPlane(ctx, node); err != nil {
			t.Fatal(err)
		}
	}
	execute(t, url, "UPDATE data_planes SET last_seen_at = now() - interval '2 hours' WHERE name <> 'pod'")
	if err := s.ForgetEphemeral(ctx, time.Hour); err != nil {
		t.Fatal(err)
	}
	nodes, err := s.DataPlanes(ctx)
	if err != nil || len(nodes) != 2 || nodes[0].Name != "machine" || nodes[1].Name != "pod" {
		t.Errorf("%+v, %v", nodes, err)
	}
}

// A database of version 0.1.0 gets the new schema when the control plane starts,
// and keeps its content.
func TestUpgradeFromTheFirstVersion(t *testing.T) {
	url := testdb.New(t)
	first, err := os.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	execute(t, url, string(first)+`
		CREATE TABLE schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());
		INSERT INTO schema_migrations (name) VALUES ('migrations/0001_init.sql');
		INSERT INTO entities (id, workspace, kind, name, spec) VALUES (gen_random_uuid(), 'default', 'consumer', 'ada', '{"name":"ada"}');
		INSERT INTO snapshots (version, body, signature) VALUES (nextval('snapshot_version'), '{"version":1}', '');
		INSERT INTO data_planes (name, agent_version, snapshot_version) VALUES ('gateway-1', '0.1.0', 1)`)

	s, ctx := open(t, url), t.Context()
	if snapshot, err := s.LatestSnapshot(ctx); err != nil || snapshot.Version != 1 {
		t.Errorf("version %d, %v: the gateways must not reload", snapshot.Version, err)
	}
	if safe, err := s.SafeDefaults(ctx); err != nil || safe {
		t.Errorf("%v, %v: an update imposes nothing", safe, err)
	}
	if required, err := s.SecondFactor(ctx); err != nil || len(required.Methods) > 0 {
		t.Errorf("%+v, %v", required, err)
	}
	if nodes, err := s.DataPlanes(ctx); err != nil || len(nodes) != 1 {
		t.Errorf("%+v, %v", nodes, err)
	}
	if _, err := s.Create(ctx, service(t, "s", "a.b")); err != nil {
		t.Fatal(err)
	}
	if _, body := latest(t, s); len(body.Consumers) != 1 || len(body.Services) != 1 {
		t.Errorf("%+v", body)
	}
	if entries, err := s.Audit(ctx, store.AuditFilter{Limit: 10}); err != nil || len(entries) != 1 {
		t.Errorf("%+v, %v", entries, err)
	}
}

// The paths of a plugin must respect the hosts of the workspace, as a route does.
func TestHostsOfPluginPaths(t *testing.T) {
	s := open(t, testdb.New(t))
	if _, err := s.UpdateWorkspace(t.Context(), "default", limitHosts([]string{"shop.example.com"})); err != nil {
		t.Fatal(err)
	}
	create := func(hosts string) error {
		_, err := s.Create(t.Context(), config.Entity{Workspace: "default", Kind: config.KindPlugin, Name: "llm", Spec: json.RawMessage(
			`{"name":"llm","plugin":"llm-proxy","enabled":true,"paths":["/llm"]` + hosts + `,"config":{"providers":[{"provider":"openai"}]}}`)})
		return err
	}
	var invalid *config.ValidationError
	if err := create(`,"hosts":["other.example.com"]`); !errors.As(err, &invalid) || invalid.Problems[0].Entity != "plugin/llm" {
		t.Errorf("got %v", err)
	}
	if err := create(""); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.LatestSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(snapshot.Body), `"hosts":["shop.example.com"]`) {
		t.Errorf("the route of the plugin must follow the hosts: %s", snapshot.Body)
	}
}

// A former version may have written the last snapshot in its own way.
func TestRefresh(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	if _, err := s.Put(ctx, service(t, "orders", "orders.test")); err != nil {
		t.Fatal(err)
	}
	// The database keeps these keys in another order.
	if _, err := s.Put(ctx, entity(t, "default", config.KindPlugin, `{"name":"cors","plugin":"cors","config":{"credentials":true,"origins":["https://a.test"]}}`)); err != nil {
		t.Fatal(err)
	}
	refresh := func(want uint64) config.Snapshot {
		t.Helper()
		if err := s.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		snapshot, body := latest(t, s)
		if snapshot.Version != want {
			t.Errorf("version %d, want %d", snapshot.Version, want)
		}
		return body
	}
	before, _ := latest(t, s)
	refresh(before.Version)
	execute(t, url, "UPDATE snapshots SET body = '{}'")
	if body := refresh(before.Version + 2); len(body.Services) != 1 {
		t.Errorf("got %+v", body)
	}

	// The version that refuses the configuration leaves the last one.
	execute(t, url, `UPDATE entities SET spec = spec || '{"upstream":"none"}' WHERE name = 'orders'`)
	var invalid *config.ValidationError
	if err := s.Refresh(ctx); !errors.As(err, &invalid) {
		t.Errorf("got %v", err)
	}
	if after, _ := latest(t, s); after.Version != before.Version+2 {
		t.Errorf("version %d", after.Version)
	}
	execute(t, url, "ALTER TABLE snapshots RENAME TO other")
	execute(t, url, `UPDATE entities SET spec = spec - 'upstream'`)
	if err := s.Refresh(ctx); err == nil {
		t.Error("the snapshots are missing")
	}
	execute(t, url, "ALTER TABLE entities RENAME TO others")
	if err := s.Refresh(ctx); err == nil {
		t.Error("the configuration is missing")
	}
}
