package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestCheckUnused(t *testing.T) {
	url := testdb.New(t)
	if err := store.CheckUnused(t.Context(), url); err != nil {
		t.Error(err)
	}
	open(t, url)
	if err := store.CheckUnused(t.Context(), url); !errors.Is(err, store.ErrUsedDatabase) {
		t.Errorf("got %v", err)
	}
	if err := store.CheckUnused(t.Context(), "postgres://a:b@127.0.0.1:1/c"); err == nil {
		t.Error("an unreachable database is new")
	}
}

func TestTokenOfAGateway(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	inAnHour := time.Now().Add(time.Hour)
	create := func(hash string) error {
		_, err := s.CreateJoinToken(ctx, hash, store.JoinToken{Name: "edge", ExpiresAt: inAnHour})
		return err
	}
	for _, hash := range []string{"h1", "h2"} { // the second one replaces the first one
		if err := create(hash); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := s.JoinTokens(ctx); err != nil || len(list) != 1 || list[0].Name != "edge" || list[0].LastUsedAt != nil {
		t.Errorf("%+v, %v", list, err)
	}
	if err := s.SaveDataPlane(ctx, store.DataPlane{Name: "edge", CertificateLine: "a1"}); err != nil {
		t.Fatal(err)
	}
	if err := create("h3"); !errors.Is(err, store.ErrConnected) {
		t.Errorf("the name of a connected gateway: got %v", err)
	}

	for _, test := range []struct {
		hash, key string
		want      error
	}{{"h1", "k1", store.ErrNotFound}, {"h2", "k1", nil}, {"h2", "k1", nil}, {"h2", "k2", store.ErrNotFound}} {
		if token, err := s.UseJoinToken(ctx, test.hash, test.key); !errors.Is(err, test.want) || err == nil && token.Name != "edge" {
			t.Errorf("%+v: %+v, %v", test, token, err)
		}
	}
	if removed, err := s.RemovedCertificates(ctx); err != nil || len(removed) != 1 || removed[0] != "a1" {
		t.Errorf("the previous gateway keeps its certificate: %v, %v", removed, err)
	}
	if list, err := s.JoinTokens(ctx); err != nil || len(list) != 0 {
		t.Errorf("a used token is listed: %+v, %v", list, err)
	}
	if err := create("h4"); err != nil {
		t.Fatal(err)
	}
	execute(t, url, "UPDATE join_tokens SET expires_at = now()")
	if _, err := s.UseJoinToken(ctx, "h4", "k1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an expired token: got %v", err)
	}
}

func TestTokensOfManyGateways(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	wanted := store.JoinToken{Name: "shop", Cluster: "payments", ExpiresAt: time.Now().Add(time.Hour)}
	if _, err := s.CreateJoinToken(ctx, "h1", wanted); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no such cluster: got %v", err)
	}
	if _, err := s.PutCluster(ctx, "payments", config.SnapshotCluster{}); err != nil {
		t.Fatal(err)
	}
	if token, err := s.CreateJoinToken(ctx, "h1", wanted); err != nil || token.Cluster != "payments" {
		t.Fatalf("%+v, %v", token, err)
	}
	for _, hash := range []string{"f1", "f2"} {
		if err := s.CreateLocalJoinToken(ctx, hash, wanted.ExpiresAt); err != nil {
			t.Fatal(err)
		}
	}
	for hash, want := range map[string]string{"h1": "payments", "f1": "", "f2": ""} {
		for _, key := range []string{"k1", "k2"} {
			if token, err := s.UseJoinToken(ctx, hash, key); err != nil || token.Cluster != want {
				t.Errorf("%s: %+v, %v", hash, token, err)
			}
		}
	}
	if list, err := s.JoinTokens(ctx); err != nil || len(list) != 1 || list[0].LastUsedAt == nil {
		t.Errorf("%+v, %v", list, err)
	}
	if err := s.DeleteJoinToken(ctx, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the token of a file: got %v", err)
	}
	if err := s.DeleteJoinToken(ctx, "shop"); err != nil {
		t.Error(err)
	}
	if _, err := s.UseJoinToken(ctx, "h1", "k3"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a revoked token: got %v", err)
	}
	if log, err := s.Audit(ctx, store.AuditFilter{Kind: "join_token", Limit: 10}); err != nil || len(log) != 2 {
		t.Errorf("%+v, %v", log, err)
	}
}

// A gateway that reports every minute may be silent for two.
func TestSlowGatewayIsConnected(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	for name, period := range map[string]time.Duration{"slow": time.Minute, "fast": 5 * time.Second} {
		if err := s.SaveDataPlane(ctx, store.DataPlane{Name: name, Ephemeral: true, ReportPeriod: period}); err != nil {
			t.Fatal(err)
		}
	}
	execute(t, url, "UPDATE data_planes SET last_seen_at = now() - interval '2 minutes'")
	for name, want := range map[string]error{"slow": store.ErrConnected, "fast": nil} {
		if _, err := s.CreateJoinToken(ctx, name, store.JoinToken{Name: name, ExpiresAt: time.Now().Add(time.Hour)}); !errors.Is(err, want) {
			t.Errorf("a token for %s: got %v", name, err)
		}
		if err := s.RemoveDataPlane(ctx, name); !errors.Is(err, want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestRemoveDataPlane(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	for _, d := range []store.DataPlane{
		{Name: "edge", CertificateLine: "a1"}, {Name: "pod", Ephemeral: true},
		{Name: "payments.1", Cluster: "payments", CertificateLine: "b1"}, {Name: "payments.2", Cluster: "payments", CertificateLine: "b1"},
	} {
		if err := s.SaveDataPlane(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]error{"none": store.ErrNotFound, "pod": store.ErrConnected, "payments.1": store.ErrSharedCertificate, "edge": nil} {
		if err := s.RemoveDataPlane(ctx, name); !errors.Is(err, want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// Its connection may still report for a few seconds.
	if err := s.SaveDataPlane(ctx, store.DataPlane{Name: "edge", CertificateLine: "a1"}); err != nil {
		t.Fatal(err)
	}
	execute(t, url, "UPDATE data_planes SET last_seen_at = now() - interval '1 day' WHERE name = 'pod'")
	if err := s.RemoveDataPlane(ctx, "pod"); err != nil {
		t.Errorf("a pod that left: got %v", err)
	}
	if left, err := s.DataPlanes(ctx); err != nil || len(left) != 2 {
		t.Errorf("%+v, %v", left, err)
	}
	if removed, err := s.RemovedCertificates(ctx); err != nil || len(removed) != 1 {
		t.Errorf("%v, %v", removed, err)
	}
	if log, err := s.Audit(ctx, store.AuditFilter{Kind: "data_plane", Limit: 10}); err != nil || len(log) != 2 {
		t.Errorf("%+v, %v", log, err)
	}
}
