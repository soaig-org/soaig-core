package store_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestRights(t *testing.T) {
	rights := store.Rights{Roles: map[string]store.Role{"payments": store.RoleEditor, "payroll": store.RoleNone, "*": store.RoleViewer}}
	for workspace, want := range map[string]store.Role{"payments": store.RoleEditor, "payroll": "", "other": store.RoleViewer} {
		if got := rights.In(workspace); got != want {
			t.Errorf("%s: got %q, want %q", workspace, got, want)
		}
	}
	if got := (store.Rights{}).In("payments"); got != "" {
		t.Errorf("without role: got %q", got)
	}
	if got := (store.Rights{Administrator: true}).In("payments"); got != store.RoleEditor {
		t.Errorf("administrator: got %q", got)
	}
}

func TestWhoReadsAllTheWorkspaces(t *testing.T) {
	for _, c := range []struct {
		rights store.Rights
		want   bool
	}{
		{store.Rights{Administrator: true, Roles: map[string]store.Role{"payroll": store.RoleNone}}, true},
		{roles("*", store.RoleViewer), true},
		{roles("payments", store.RoleEditor), false},
		{store.Rights{Roles: map[string]store.Role{"*": store.RoleEditor, "payroll": store.RoleNone}}, false},
	} {
		if got := c.rights.ReadsAll(); got != c.want {
			t.Errorf("%+v: got %t", c.rights, got)
		}
	}
}

func roles(workspace string, role store.Role) store.Rights {
	return store.Rights{Roles: map[string]store.Role{workspace: role}}
}

func TestUsers(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	created, err := s.CreateUser(ctx, "ada", store.Profile{}, roles("default", store.RoleEditor), "hash")
	if err != nil || created.CreatedAt.IsZero() || created.In("default") != store.RoleEditor {
		t.Fatalf("%+v, %v", created, err)
	}
	if _, err := s.CreateUser(ctx, "ada", store.Profile{}, store.Rights{}, "hash"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("got %v", err)
	}
	if _, err := s.CreateUser(ctx, "bob", store.Profile{}, store.Rights{Administrator: true}, "hash"); err != nil {
		t.Fatal(err)
	}
	if page, err := s.Users(ctx, "ada", 10); err != nil || len(page) != 1 || page[0].Name != "bob" {
		t.Errorf("%+v, %v", page, err)
	}
	if _, err := s.UpdateUser(ctx, "ada", store.ProfileUpdate{}, roles("default", store.RoleViewer), ""); err != nil {
		t.Fatal(err)
	}
	if hash, err := s.Credentials(ctx, "ada"); err != nil || hash.PasswordHash != "hash" {
		t.Errorf("the password changed: %q, %v", hash, err)
	}
	for _, former := range []string{"hash", "changed meanwhile"} {
		if err := s.RenewPasswordHash(ctx, store.Credentials{Name: "ada", PasswordHash: former}, "renewed from "+former); err != nil {
			t.Fatal(err)
		}
	}
	if hash, err := s.Credentials(ctx, "ada"); err != nil || hash.PasswordHash != "renewed from hash" {
		t.Errorf("the hash was not renewed once: %q, %v", hash, err)
	}
	if got, err := s.User(ctx, "ada"); err != nil || got.In("default") != store.RoleViewer {
		t.Errorf("%+v, %v", got, err)
	}
	if err := s.DeleteUser(ctx, "ada"); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"User":        func() error { _, err := s.User(ctx, "ada"); return err },
		"Credentials": func() error { _, err := s.Credentials(ctx, "ada"); return err },
		"UpdateUser": func() error {
			_, err := s.UpdateUser(ctx, "ada", store.ProfileUpdate{}, store.Rights{}, "")
			return err
		},
		"ChangePassword": func() error { return s.ChangePassword(ctx, "ada", "new", "") },
		"DeleteUser":     func() error { return s.DeleteUser(ctx, "ada") },
	} {
		if err := call(); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestProfiles(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	ada := store.Profile{FirstName: "Ada", LastName: "Lovelace", Email: "ada@example.com"}
	created, err := s.CreateUser(ctx, "ada", ada, store.Rights{}, "hash")
	if err != nil || created.Profile != ada {
		t.Fatalf("%+v, %v", created, err)
	}
	for _, login := range []string{"ada", "ada@example.com"} {
		if got, err := s.Credentials(ctx, login); err != nil || got.Name != "ada" {
			t.Errorf("%s: %+v, %v", login, got, err)
		}
	}
	if _, err := s.CreateUser(ctx, "bob", ada, store.Rights{}, "hash"); !errors.Is(err, store.ErrEmailTaken) {
		t.Errorf("same address: %v", err)
	}
	for _, name := range []string{"bob", "carol"} { // several users may have no address
		if _, err := s.CreateUser(ctx, name, store.Profile{}, store.Rights{}, "hash"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Credentials(ctx, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no login: %v", err)
	}
	if _, err := s.UpdateUser(ctx, "bob", store.ProfileUpdate{Email: &ada.Email}, store.Rights{}, ""); !errors.Is(err, store.ErrEmailTaken) {
		t.Errorf("same address: %v", err)
	}

	name, nothing := "Byron", ""
	updated, err := s.UpdateUser(ctx, "ada", store.ProfileUpdate{LastName: &name, Email: &nothing}, store.Rights{}, "")
	if want := (store.Profile{FirstName: "Ada", LastName: "Byron"}); err != nil || updated.Profile != want {
		t.Errorf("%+v, %v", updated, err)
	}
	if err := s.OpenSession(ctx, "ada", "session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if caller, err := s.Authenticate(ctx, "session", 0); err != nil || caller.Profile != updated.Profile {
		t.Errorf("%+v, %v", caller, err)
	}
	expectTraceWithoutProfile(t, s)
}

// expectTraceWithoutProfile checks that the last change of ada is recorded, and
// that the trace, which is never deleted, holds nothing personal.
func expectTraceWithoutProfile(t *testing.T, s *store.Store) {
	t.Helper()
	entries, err := s.Audit(t.Context(), store.AuditFilter{Name: "ada", Limit: 10})
	if err != nil || len(entries) != 2 || !strings.Contains(string(entries[0].After), "profile_changed") {
		t.Fatalf("%+v, %v", entries, err)
	}
	for _, entry := range entries {
		if trace := string(entry.Before) + string(entry.After); strings.Contains(trace, "Ada") || strings.Contains(trace, "example.com") {
			t.Errorf("the trace keeps %s", trace)
		}
	}
}

func TestIdleSessions(t *testing.T) {
	const idle = 30 * time.Minute
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	later := time.Now().Add(time.Hour)
	if _, err := s.CreateUser(ctx, "ada", store.Profile{}, store.Rights{}, "hash"); err != nil {
		t.Fatal(err)
	}
	if err := s.OpenSession(ctx, "ada", "session", later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateToken(ctx, "ada", "token", store.Token{Name: "ci", ExpiresAt: later}); err != nil {
		t.Fatal(err)
	}
	check := func(hash string, idle time.Duration, unused string, want error) {
		t.Helper()
		execute(t, url, "UPDATE tokens SET last_used_at = now() - interval '"+unused+"'")
		if _, err := s.Authenticate(ctx, hash, idle); !errors.Is(err, want) {
			t.Errorf("%s unused for %s, %v at most: %v", hash, unused, idle, err)
		}
	}
	check("session", idle, "29 minutes", nil)
	// Its use counts: five minutes later, it would have ended without.
	execute(t, url, "UPDATE tokens SET last_used_at = last_used_at - interval '5 minutes'")
	if _, err := s.Authenticate(ctx, "session", idle); err != nil {
		t.Error(err)
	}
	check("session", idle, "31 minutes", store.ErrNotFound)
	check("session", 0, "50 minutes", nil)
	check("token", idle, "50 minutes", nil)
}

func TestSessionsAndTokens(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	later := time.Now().Add(time.Hour)
	if _, err := s.CreateUser(ctx, "ada", store.Profile{}, roles("*", store.RoleViewer), "hash"); err != nil {
		t.Fatal(err)
	}
	works := func(hash string) bool {
		t.Helper()
		_, err := s.Authenticate(ctx, hash, 0)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		return err == nil
	}
	start := func(hashes ...string) {
		t.Helper()
		for _, hash := range hashes {
			if err := s.OpenSession(ctx, "ada", hash, later); err != nil {
				t.Fatal(err)
			}
		}
	}

	start("one", "two")
	c, err := s.Authenticate(ctx, "one", 0)
	if err != nil || c.Name != "ada" || !c.Session || c.In("default") != store.RoleViewer {
		t.Errorf("%+v, %v", c, err)
	}
	if u, _ := s.User(ctx, "ada"); u.LastSeenAt == nil {
		t.Error("the sign in left no trace")
	}
	if _, err := s.CreateToken(ctx, "ada", "token", store.Token{Name: "ci", ExpiresAt: later, Scope: store.ScopeMonitoring}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateToken(ctx, "ada", "other", store.Token{Name: "ci", ExpiresAt: later}); !errors.Is(err, store.ErrConflict) {
		t.Errorf("got %v", err)
	}
	if c, err := s.Authenticate(ctx, "token", 0); err != nil || c.Session || c.Scope != store.ScopeMonitoring {
		t.Errorf("%+v, %v", c, err)
	}

	if err := s.ChangePassword(ctx, "ada", "new", "one"); err != nil {
		t.Fatal(err)
	}
	if !works("one") || works("two") || !works("token") {
		t.Error("a new password must only close the other sessions")
	}
	if _, err := s.UpdateUser(ctx, "ada", store.ProfileUpdate{}, roles("*", store.RoleViewer), "newer"); err != nil {
		t.Fatal(err)
	}
	if works("one") {
		t.Error("a password set by an administrator must close every session")
	}

	start("three")
	if err := s.CloseSession(ctx, "three"); err != nil || works("three") {
		t.Errorf("the session is still open, %v", err)
	}
	if list, err := s.Tokens(ctx, "ada"); err != nil || len(list) != 1 || list[0].Name != "ci" {
		t.Errorf("%+v, %v", list, err)
	}
	if err := s.DeleteToken(ctx, "ada", "ci"); err != nil || works("token") {
		t.Errorf("the token still works, %v", err)
	}
	if err := s.DeleteToken(ctx, "ada", "ci"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}

	if err := s.OpenSession(ctx, "ada", "past", time.Now().Add(-time.Second)); err != nil || works("past") {
		t.Errorf("an expired session works, %v", err)
	}
	start("last")
	if err := s.DeleteUser(ctx, "ada"); err != nil || works("last") {
		t.Errorf("the session of a deleted user works, %v", err)
	}
}

// Someone who creates a workspace again must not share it with former members.
func TestDeletedWorkspacesTakeTheirRoles(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	if _, err := s.CreateWorkspace(ctx, "team", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "ada", store.Profile{}, roles("team", store.RoleEditor), "hash"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorkspace(ctx, "team"); err != nil {
		t.Fatal(err)
	}
	if u, err := s.User(ctx, "ada"); err != nil || u.In("team") != "" {
		t.Errorf("%+v, %v", u, err)
	}
}

func TestAudit(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), store.WithAuthor(t.Context(), "ada")
	steps := []func() error{
		func() error { _, err := s.CreateWorkspace(ctx, "team", store.Settings{}); return err },
		func() error { _, err := s.Create(ctx, service(t, "s", "old.local")); return err },
		func() error { _, err := s.Put(ctx, service(t, "s", "new.local")); return err },
		func() error { return s.Delete(ctx, "default", config.KindService, "s") },
		func() error {
			_, err := s.CreateUser(ctx, "bob", store.Profile{}, store.Rights{}, "secret-hash")
			return err
		},
		func() error { return s.ChangePassword(ctx, "bob", "other-hash", "") },
		func() error { return s.DeleteWorkspace(t.Context(), "team") },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	entries, err := s.Audit(ctx, store.AuditFilter{Limit: 100})
	if err != nil || len(entries) != len(steps) {
		t.Fatalf("%d entries, %v", len(entries), err)
	}
	updated := entries[4]
	if updated.Action != config.ActionUpdate || updated.Author != "ada" || *updated.Workspace != "default" ||
		!strings.Contains(string(updated.Before), "old.local") || !strings.Contains(string(updated.After), "new.local") {
		t.Errorf("%+v", updated)
	}
	if deleted := entries[3]; deleted.After != nil || !strings.Contains(string(deleted.Before), "new.local") {
		t.Errorf("%+v", deleted)
	}
	if created := entries[5]; created.Before != nil {
		t.Errorf("%+v", created)
	}
	if password := string(entries[1].After); !strings.Contains(password, "password_changed") || strings.Contains(password, "hash") {
		t.Errorf("got %s", password)
	}
	if entries[0].Author != "control-plane" {
		t.Errorf("without author: got %q", entries[0].Author)
	}

	for name, c := range map[string]struct {
		filter store.AuditFilter
		want   int
	}{
		"workspace":       {store.AuditFilter{Workspace: "default"}, 3},
		"kind":            {store.AuditFilter{Kind: "user"}, 2},
		"name":            {store.AuditFilter{Name: "bob"}, 2},
		"author":          {store.AuditFilter{Author: "ada"}, 6},
		"workspaces only": {store.AuditFilter{WorkspacesOnly: true}, 5},
		"next page":       {store.AuditFilter{Before: entries[4].ID}, 2},
	} {
		c.filter.Limit = 100
		if got, err := s.Audit(ctx, c.filter); err != nil || len(got) != c.want {
			t.Errorf("%s: got %d entries, want %d, %v", name, len(got), c.want, err)
		}
	}
	if page, _ := s.Audit(ctx, store.AuditFilter{Limit: 2}); len(page) != 2 {
		t.Errorf("got %d entries", len(page))
	}
}

func TestAccountWritesAreAtomic(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	if _, err := s.CreateUser(ctx, "ada", store.Profile{}, store.Rights{}, "hash"); err != nil {
		t.Fatal(err)
	}
	writes := map[string]func() error{
		"CreateWorkspace": func() error { _, err := s.CreateWorkspace(ctx, "team", store.Settings{}); return err },
		"DeleteWorkspace": func() error { return s.DeleteWorkspace(ctx, "default") },
		"CreateUser":      func() error { _, err := s.CreateUser(ctx, "bob", store.Profile{}, store.Rights{}, "hash"); return err },
		"UpdateUser": func() error {
			_, err := s.UpdateUser(ctx, "ada", store.ProfileUpdate{}, store.Rights{Administrator: true}, "new")
			return err
		},
		"ChangePassword": func() error { return s.ChangePassword(ctx, "ada", "new", "") },
		"DeleteUser":     func() error { return s.DeleteUser(ctx, "ada") },
	}
	refused := func(reason string, names ...string) {
		t.Helper()
		for _, name := range names {
			if err := writes[name](); err == nil {
				t.Errorf("%s: %s succeeded", reason, name)
			}
		}
		execute(t, url, `DO $$ BEGIN
			ASSERT (SELECT count(*) = 1 AND bool_and(password_hash = 'hash' AND NOT administrator) FROM users);
			ASSERT (SELECT count(*) = 1 FROM workspaces); END $$`)
	}
	execute(t, url, "ALTER TABLE audit_log RENAME TO other")
	refused("no audit log", "CreateWorkspace", "DeleteWorkspace", "CreateUser", "UpdateUser", "ChangePassword", "DeleteUser")
	execute(t, url, "ALTER TABLE other RENAME TO audit_log; ALTER TABLE tokens RENAME TO other")
	refused("no tokens", "UpdateUser", "ChangePassword")
	execute(t, url, "ALTER TABLE users ADD CHECK (NOT administrator AND password_hash = 'hash')")
	refused("refused values", "UpdateUser", "ChangePassword")
	execute(t, url, "CREATE TABLE holders (name text REFERENCES users (name)); INSERT INTO holders VALUES ('ada')")
	refused("the row is kept", "DeleteUser")
}

// A token has the rights of its user: whoever reads the log must know that it exists, and
// until when.
func TestAuditOfTokens(t *testing.T) {
	s := open(t, testdb.New(t))
	ctx := store.WithAuthor(t.Context(), "ada")
	if _, err := s.CreateUser(t.Context(), "ada", store.Profile{}, store.Rights{}, "hash"); err != nil {
		t.Fatal(err)
	}
	wanted := store.Token{Name: "ci", ExpiresAt: time.Now().Add(time.Hour), Scope: store.ScopeMonitoring}
	if _, err := s.CreateToken(ctx, "ada", "secret-hash", wanted); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateToken(ctx, "ada", "other-hash", wanted); !errors.Is(err, store.ErrConflict) {
		t.Errorf("got %v", err)
	}
	if err := s.DeleteToken(ctx, "ada", "ci"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteToken(ctx, "ada", "ci"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}

	entries, err := s.Audit(t.Context(), store.AuditFilter{Kind: "token", Limit: 10})
	if err != nil || len(entries) != 2 {
		t.Fatalf("%+v, %v", entries, err)
	}
	deleted, created := entries[0], entries[1]
	if created.Action != config.ActionCreate || created.Author != "ada" || created.Name != "ci" || created.Workspace != nil || created.Before != nil {
		t.Errorf("%+v", created)
	}
	if deleted.Action != config.ActionDelete || deleted.After != nil {
		t.Errorf("%+v", deleted)
	}
	document := string(created.After)
	if document != string(deleted.Before) || !strings.Contains(document, "expires_at") ||
		!strings.Contains(document, store.ScopeMonitoring) || strings.Contains(document, "hash") {
		t.Errorf("got %s, then %s", document, deleted.Before)
	}
}
