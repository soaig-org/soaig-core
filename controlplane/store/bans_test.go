package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestLiftedBansReachTheGateways(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	if _, err := s.CreateWorkspace(ctx, "shop", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	before, _ := latest(t, s)
	for range 2 { // the second time replaces the first one
		if err := s.LiftBan(ctx, "shop", "198.51.100.7"); err != nil {
			t.Fatal(err)
		}
	}
	after, body := latest(t, s)
	if after.Version <= before.Version || len(body.LiftedBans) != 1 || body.LiftedBans[0].Address != "198.51.100.7" ||
		time.Since(time.Unix(body.LiftedBans[0].LiftedAt, 0)).Abs() > time.Minute {
		t.Errorf("version %d after %d, %+v", after.Version, before.Version, body.LiftedBans)
	}
	// They stay in the next versions of the configuration.
	if _, err := s.Create(ctx, service(t, "s", "x")); err != nil {
		t.Fatal(err)
	}
	if _, body := latest(t, s); len(body.LiftedBans) != 1 {
		t.Errorf("%+v", body.LiftedBans)
	}
	entries, err := s.Audit(ctx, store.AuditFilter{Kind: "ban", Limit: 10})
	if err != nil || len(entries) != 2 || *entries[0].Workspace != "shop" || entries[0].Name != "198.51.100.7" {
		t.Errorf("%+v, %v", entries, err)
	}
	if err := s.LiftBan(ctx, "none", "198.51.100.7"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}

	forgetOldLiftedBans(t, s, url)
	if err := s.DeleteWorkspace(ctx, "shop"); err != nil {
		t.Error(err)
	}
	if lifted, err := s.LiftedBans(ctx); err != nil || len(lifted) != 1 || lifted[0].Workspace != "default" {
		t.Errorf("%+v, %v", lifted, err)
	}
}

// No gateway remembers a ban that long.
func forgetOldLiftedBans(t *testing.T, s *store.Store, url string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	if _, err := conn.Exec(t.Context(), "UPDATE lifted_bans SET lifted_at = now() - interval '62 days'"); err != nil {
		t.Fatal(err)
	}
	if err := s.LiftBan(t.Context(), "default", "2001:db8::/64"); err != nil {
		t.Fatal(err)
	}
	if lifted, err := s.LiftedBans(t.Context()); err != nil || len(lifted) != 1 {
		t.Errorf("%+v, %v", lifted, err)
	}
}
