package store_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestAlertsOfAWorkspace(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	if _, err := s.CreateWorkspace(ctx, "shop", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Alerts(ctx, "shop"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	welcome := &store.Email{Subject: "Welcome", Body: "Hello."}
	for _, wanted := range []store.Alerts{
		{Workspace: "shop", Addresses: []string{"a@x"}, MinSeverity: "info"},
		{Workspace: "shop", Addresses: []string{"a@x", "b@x"}, MinSeverity: "critical"},
		{Addresses: []string{"root@x"}, MinSeverity: "warning"},
	} {
		if err := s.PutAlerts(ctx, wanted, welcome); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.Alerts(ctx, "shop"); err != nil || len(got.Addresses) != 2 || got.MinSeverity != "critical" {
		t.Errorf("%+v, %v", got, err)
	}
	if err := s.PutAlerts(ctx, store.Alerts{Workspace: "none", Addresses: []string{}, MinSeverity: "info"}, nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	var welcomed []string
	for {
		email, err := s.TakeEmail(ctx)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		welcomed = append(welcomed, email.Recipient)
	}
	if !slices.Equal(welcomed, []string{"a@x", "b@x", "root@x"}) {
		t.Errorf("got %v", welcomed)
	}
	entries, err := s.Audit(ctx, store.AuditFilter{Kind: "alerts", Limit: 10})
	if err != nil || len(entries) != 3 || entries[0].Workspace != nil || *entries[1].Workspace != "shop" || entries[1].Action != "update" {
		t.Errorf("%+v, %v", entries, err)
	}
	// The log is never deleted, and more people read it than the addresses.
	for _, entry := range entries {
		if strings.Contains(string(entry.Before)+string(entry.After), "@") || !strings.Contains(string(entry.After), `"addresses_changed": true`) {
			t.Errorf("before %s, after %s", entry.Before, entry.After)
		}
	}
	if err := s.DeleteWorkspace(ctx, "shop"); err != nil {
		t.Error(err)
	}
	if _, err := s.Alerts(ctx, "shop"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a new workspace would inherit the addresses: got %v", err)
	}
}

func TestEmailsAreWrittenOnce(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	if err := s.PutAlerts(ctx, store.Alerts{Addresses: []string{"a@x"}, MinSeverity: "info"}, nil); err != nil {
		t.Fatal(err)
	}
	var news []store.News
	write := func(n store.News) []store.Email {
		news = append(news, n)
		return []store.Email{{Recipient: "a@x", Subject: "News", Body: "Some."}}
	}
	pass := func() {
		t.Helper()
		if err := s.WriteEmails(ctx, write); err != nil {
			t.Fatal(err)
		}
	}
	find := func(object string) {
		t.Helper()
		if err := s.SaveProblems(ctx, []store.FoundProblem{{ProblemKey: store.ProblemKey{Kind: "k", Object: object}, Severity: "info", Message: "m"}}); err != nil {
			t.Fatal(err)
		}
	}
	find("before") // open before the emails exist
	pass()
	pass()
	if len(news) != 0 {
		t.Fatalf("%+v", news)
	}
	find("after")
	execute(t, url, "UPDATE problems SET last_seen_at = now() - interval '1 hour' WHERE object = 'before'")
	find("after")
	pass()
	pass()
	if len(news) != 1 || len(news[0].Opened) != 1 || news[0].Opened[0].Object != "after" || len(news[0].Ended) != 1 || len(news[0].Alerts) != 1 {
		t.Fatalf("%+v", news)
	}

	// Two instances never take the same one, and it comes back unless it is deleted.
	email, err := s.TakeEmail(ctx)
	if err != nil || email.Subject != "News" {
		t.Fatalf("%+v, %v", email, err)
	}
	if _, err := s.TakeEmail(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	execute(t, url, "DO $$ BEGIN ASSERT (SELECT next_try_at - now() BETWEEN interval '50 seconds' AND interval '1 minute' FROM emails); END $$")
	execute(t, url, "UPDATE emails SET next_try_at = now()")
	if again, err := s.TakeEmail(ctx); err != nil || again.ID != email.ID {
		t.Errorf("%+v, %v", again, err)
	}
	execute(t, url, "UPDATE emails SET next_try_at = now()")
	if err := s.DeleteEmail(ctx, email.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeEmail(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	execute(t, url, "INSERT INTO emails (recipient, subject, body, created_at) VALUES ('a', 'b', 'c', now() - interval '25 hours')")
	if old, err := s.TakeEmail(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("%+v is too old, %v", old, err)
	}
}

func TestAlertsAreAtomic(t *testing.T) {
	for name, statement := range map[string]string{
		"audit":  "ALTER TABLE audit_log RENAME TO other",
		"emails": "ALTER TABLE emails RENAME TO other",
	} {
		url := testdb.New(t)
		s := open(t, url)
		execute(t, url, statement)
		if err := s.PutAlerts(t.Context(), store.Alerts{Addresses: []string{"a@x"}, MinSeverity: "info"}, &store.Email{}); err == nil {
			t.Errorf("%s: no error", name)
		}
		execute(t, url, "DO $$ BEGIN ASSERT NOT EXISTS (SELECT FROM alerts); END $$")
	}
}

func TestEmailsWithoutTheirTables(t *testing.T) {
	for _, table := range []string{"problems", "alerts_cursor", "alerts", "clusters"} {
		url := testdb.New(t)
		s, ctx := open(t, url), t.Context()
		if err := s.WriteEmails(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveProblems(ctx, []store.FoundProblem{{ProblemKey: store.ProblemKey{Kind: "k"}, Severity: "info"}}); err != nil {
			t.Fatal(err)
		}
		execute(t, url, "ALTER TABLE "+table+" RENAME TO other")
		if err := s.WriteEmails(ctx, func(store.News) []store.Email { return nil }); err == nil {
			t.Errorf("%s: no error", table)
		}
	}
}
