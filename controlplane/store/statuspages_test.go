package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestStatusPagesAreAtomic(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	page := store.StatusPage{Workspace: "default", Token: "a", Title: "Shop", TimeZone: "UTC", Services: []store.PublicService{{Service: "s", Name: "S"}}}
	if _, err := s.PutStatusPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	if pages, err := s.StatusPages(ctx); err != nil || len(pages) != 1 || pages[0].Services[0].Name != "S" {
		t.Errorf("%+v, %v", pages, err)
	}
	unknown := page
	unknown.Workspace, unknown.Token = "none", "b"
	if _, err := s.PutStatusPage(ctx, unknown); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	execute(t, url, "ALTER TABLE audit_log RENAME TO other")
	page.Title = "Changed"
	if _, err := s.PutStatusPage(ctx, page); err == nil {
		t.Error("no error")
	}
	if err := s.DeleteStatusPage(ctx, "default"); err == nil {
		t.Error("no error")
	}
	execute(t, url, "DO $$ BEGIN ASSERT (SELECT title = 'Shop' FROM status_pages); END $$")
	execute(t, url, "CREATE TABLE holders (w text REFERENCES status_pages (workspace)); INSERT INTO holders VALUES ('default')")
	if err := s.DeleteStatusPage(ctx, "default"); err == nil {
		t.Error("no error")
	}
}

func TestHistoryOfTheProblems(t *testing.T) {
	url := testdb.New(t)
	l := timeline{t, open(t, url), url}
	l.see("a")
	l.wait("10 seconds")
	l.see("a")
	l.wait("8 days")
	l.see()
	l.wait("8 days")
	l.see("b")
	l.expect(true, 0) // too old for the list
	since := time.Now().Add(-store.HistoryRetention)
	if found, err := l.ProblemsSince(t.Context(), "a", "shop", since); err != nil || len(found) != 1 {
		t.Errorf("%+v, %v", found, err)
	}
	if found, err := l.ProblemsSince(t.Context(), "b", "shop", since); err != nil || len(found) != 0 {
		t.Errorf("one look is not enough: %+v, %v", found, err)
	}
	if hours, err := l.WatchedHours(t.Context()); err != nil || len(hours) == 0 || time.Since(hours[len(hours)-1]) > 2*time.Hour {
		t.Errorf("%v, %v", hours, err)
	}
	l.wait("32 days")
	l.see()
	if found, err := l.ProblemsSince(t.Context(), "a", "shop", time.Time{}); err != nil || len(found) != 0 {
		t.Errorf("%+v, %v", found, err)
	}
}
