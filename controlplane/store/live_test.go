package store_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestLiveRequests(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	execute := func(statement string) {
		t.Helper()
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	count := func() (rows int) {
		t.Helper()
		if err := conn.QueryRow(ctx, "SELECT (SELECT count(*) FROM watches) + (SELECT count(*) FROM live_requests)").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}

	nobody := store.Watch{ID: "b", Cluster: "eu", Workspaces: map[string]bool{}}
	for _, watch := range []store.Watch{{ID: "a"}, nobody, {ID: "a"}} {
		if err := s.KeepWatch(ctx, watch); err != nil {
			t.Fatal(err)
		}
	}
	// A watch on no workspace must never become one on all of them.
	watches, err := s.Watches(ctx)
	if err != nil || len(watches) != 2 || watches[0].Workspaces != nil || watches[1].Workspaces == nil || watches[1].Cluster != "eu" {
		t.Errorf("%+v, %v", watches, err)
	}
	execute("UPDATE watches SET expires_at = now() + interval '1 second' WHERE id = 'a'")
	if err := s.KeepWatch(ctx, store.Watch{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	var lasts bool
	if err := conn.QueryRow(ctx, "SELECT expires_at > now() + interval '5 seconds' FROM watches WHERE id = 'a'").Scan(&lasts); err != nil || !lasts {
		t.Errorf("the watch ends, %v", err)
	}

	if last, err := s.LastLiveRequests(ctx); err != nil || last != 0 {
		t.Errorf("%d, %v", last, err)
	}
	// The second document is not in UTF-8.
	for _, content := range []string{"{}", "\xff"} {
		if err := s.AddLiveRequests(ctx, store.LiveBatch{Gateway: "g", Cluster: "eu", Content: []byte(content)}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.LiveRequests(ctx, 0)
	if err != nil || len(all) != 2 || all[0].Gateway != "g" || all[0].Cluster != "eu" || string(all[1].Content) != "\xff" {
		t.Fatalf("%+v, %v", all, err)
	}
	if last, err := s.LastLiveRequests(ctx); err != nil || last != all[1].ID {
		t.Errorf("%d, %v", last, err)
	}
	if next, err := s.LiveRequests(ctx, all[0].ID); err != nil || len(next) != 1 {
		t.Errorf("%+v, %v", next, err)
	}

	execute("UPDATE live_requests SET received_at = now() - interval '1 minute'")
	if err := s.AddLiveRequests(ctx, store.LiveBatch{Content: []byte("{}")}); err != nil || count() != 3 {
		t.Errorf("%d rows, %v", count(), err)
	}
	execute("UPDATE live_requests SET received_at = now() - interval '1 minute'")
	execute("UPDATE watches SET expires_at = now() - interval '1 minute'")
	if watches, err := s.Watches(ctx); err != nil || len(watches) != 0 {
		t.Errorf("%+v, %v", watches, err)
	}
	if err := s.ForgetLiveRequests(ctx); err != nil || count() != 0 {
		t.Errorf("%d rows, %v", count(), err)
	}
}
