package store_test

import (
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func code(hash string) store.SignInCode {
	return store.SignInCode{Hash: hash, Challenge: "challenge", ExpiresAt: time.Now().Add(time.Minute)}
}

func putGroup(t *testing.T, s *store.Store, name string, rights store.Rights) {
	t.Helper()
	if _, err := s.PutGroup(t.Context(), name, rights); err != nil {
		t.Fatal(err)
	}
}

func TestRightsOfGroupsAddUp(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	putGroup(t, s, "readers", roles("*", store.RoleViewer))
	putGroup(t, s, "payments", store.Rights{Roles: map[string]store.Role{"payments": store.RoleEditor, "orders": store.RoleViewer}})
	putGroup(t, s, "writers", store.Rights{Roles: map[string]store.Role{"*": store.RoleEditor, "payments": store.RoleViewer}})
	putGroup(t, s, "staff", store.Rights{Roles: map[string]store.Role{"*": store.RoleViewer, "payments": store.RoleNone}})
	putGroup(t, s, "admins", store.Rights{Administrator: true})
	for i, c := range []struct {
		groups        []string
		administrator bool
		roles         map[string]store.Role
	}{
		{[]string{"readers", "payments", "unknown"}, false, map[string]store.Role{"*": "viewer", "payments": "editor", "orders": "viewer"}},
		{[]string{"writers", "payments"}, false, map[string]store.Role{"*": "editor", "payments": "editor", "orders": "editor"}},
		{[]string{"writers", "readers"}, false, map[string]store.Role{"*": "editor", "payments": "viewer"}},
		{[]string{"staff"}, false, map[string]store.Role{"*": "viewer", "payments": "none"}},
		{[]string{"staff", "payments"}, false, map[string]store.Role{"*": "viewer", "payments": "editor", "orders": "viewer"}},
		{[]string{"admins"}, true, map[string]store.Role{}},
	} {
		// The same person each time, under a name that the provider changed.
		person := store.ExternalUser{Subject: "issuer 1", Name: []string{"ada", "ada.l", "countess", "x", "y", "z"}[i], Groups: c.groups}
		if err := s.AcceptExternalUser(ctx, person, code(person.Name)); err != nil {
			t.Fatal(err)
		}
		got, err := s.User(ctx, "ada")
		if err != nil || !got.External || got.Administrator != c.administrator || !maps.Equal(got.Roles, c.roles) {
			t.Errorf("%v: %+v, %v", c.groups, got, err)
		}
	}
	if entries, err := s.Audit(ctx, store.AuditFilter{Kind: "user", Author: "ada", Limit: 10}); err != nil || len(entries) != 6 {
		t.Errorf("%+v, %v", entries, err)
	}
}

func TestGroupsThatOnlyCloseGiveNoRight(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	putGroup(t, s, "outside", roles("payments", store.RoleNone))
	person := store.ExternalUser{Subject: "issuer 1", Name: "ada", Groups: []string{"outside"}}
	if err := s.AcceptExternalUser(ctx, person, code("ada")); !errors.Is(err, store.ErrNoRole) {
		t.Errorf("got %v", err)
	}
}

func TestExternalUsers(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	later := time.Now().Add(time.Hour)
	putGroup(t, s, "team", roles("default", store.RoleEditor))
	ada := store.ExternalUser{Subject: "issuer 1", Name: "ada", Groups: []string{"team"}}
	for range 2 { // the second sign in changes nothing
		if err := s.AcceptExternalUser(ctx, ada, code("")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RedeemCode(ctx, "", "challenge", "session", later); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RedeemCode(ctx, "", "challenge", "session", later); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("used twice: %v", err)
		}
		if caller, err := s.Authenticate(ctx, "session", 0); err != nil || !caller.External || caller.In("default") != store.RoleEditor {
			t.Errorf("%+v, %v", caller, err)
		}
		if err := s.CloseSession(ctx, "session"); err != nil {
			t.Fatal(err)
		}
	}
	old := code("old")
	old.ExpiresAt = time.Now().Add(-time.Second)
	if err := s.AcceptExternalUser(ctx, ada, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemCode(ctx, "old", "challenge", "session", later); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("expired: %v", err)
	}
	if err := s.AcceptExternalUser(ctx, ada, code("new")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemCode(ctx, "new", "other", "session", later); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("wrong challenge: %v", err)
	}
	if err := s.AcceptExternalUser(ctx, store.ExternalUser{Subject: "issuer 2", Name: "ada", Groups: []string{"team"}}, code("x")); !errors.Is(err, store.ErrConflict) {
		t.Errorf("name of another: %v", err)
	}
	if _, err := s.UpdateUser(ctx, "ada", store.ProfileUpdate{}, store.Rights{Administrator: true}, ""); !errors.Is(err, store.ErrExternal) {
		t.Errorf("got %v", err)
	}
	if err := s.ResetAuthenticator(ctx, "ada"); !errors.Is(err, store.ErrExternal) {
		t.Errorf("got %v", err)
	}

	// Without the group, the code and the sessions are worth nothing.
	if err := s.OpenSession(ctx, "ada", "open", later); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteGroup(ctx, "team"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, "open", 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the session stays: %v", err)
	}
	if _, err := s.RedeemCode(ctx, "new", "challenge", "session", later); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the code stays: %v", err)
	}
	if err := s.AcceptExternalUser(ctx, ada, code("y")); !errors.Is(err, store.ErrNoRole) {
		t.Errorf("got %v", err)
	}
}

func TestProfileOfExternalUsers(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	putGroup(t, s, "team", roles("default", store.RoleEditor))
	if _, err := s.CreateUser(ctx, "local", store.Profile{Email: "ada@example.com"}, store.Rights{}, "hash"); err != nil {
		t.Fatal(err)
	}
	person := store.ExternalUser{Subject: "issuer 1", Name: "ada", FirstName: "Ada", LastName: "Lovelace", Email: "ada@example.com", Groups: []string{"team"}}
	for i, lastName := range []string{"Lovelace", "Byron"} { // the provider changes it
		person.LastName = lastName
		if err := s.AcceptExternalUser(ctx, person, code(lastName)); err != nil {
			t.Fatal(err)
		}
		want := store.Profile{FirstName: "Ada", LastName: lastName, Email: "ada@example.com"}
		if got, err := s.User(ctx, "ada"); err != nil || got.Profile != want {
			t.Errorf("sign in %d: %+v, %v", i, got, err)
		}
	}
	// The address of the provider opens nothing here.
	if got, err := s.Credentials(ctx, "ada@example.com"); err != nil || got.Name != "local" {
		t.Errorf("%+v, %v", got, err)
	}
	expectTraceWithoutProfile(t, s)
}

func TestPersonWithoutGroupLosesTheirRights(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	putGroup(t, s, "admins", store.Rights{Administrator: true})
	ada := store.ExternalUser{Subject: "issuer 1", Name: "ada", Groups: []string{"admins"}}
	if err := s.AcceptExternalUser(ctx, ada, code("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemCode(ctx, "x", "challenge", "session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	ada.Groups = nil
	if err := s.AcceptExternalUser(ctx, ada, code("y")); !errors.Is(err, store.ErrNoRole) {
		t.Errorf("got %v", err)
	}
	if caller, err := s.Authenticate(ctx, "session", 0); err != nil || caller.Administrator || len(caller.Roles) != 0 {
		t.Errorf("the open session keeps %+v, %v", caller, err)
	}
	if _, err := s.RedeemCode(ctx, "y", "challenge", "other", time.Now().Add(time.Hour)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a code was given: %v", err)
	}
}

func TestDeletedWorkspaceLeavesGroups(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	if _, err := s.CreateWorkspace(ctx, "payments", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	putGroup(t, s, "team", roles("payments", store.RoleEditor))
	if err := s.DeleteWorkspace(ctx, "payments"); err != nil {
		t.Fatal(err)
	}
	if group, err := s.Group(ctx, "team"); err != nil || len(group.Roles) != 0 {
		t.Errorf("%+v, %v", group, err)
	}
}

func TestGroupAndSignInWritesAreAtomic(t *testing.T) {
	person := store.ExternalUser{Subject: "issuer 1", Name: "ada", Groups: []string{"new"}}
	for name, statement := range map[string]string{
		"recording":       "ALTER TABLE audit_log RENAME TO other",
		"closing codes":   "ALTER TABLE sign_in_codes RENAME TO other",
		"closing tokens":  "ALTER TABLE tokens RENAME TO other",
		"saving a group":  "ALTER TABLE groups ADD CHECK (NOT administrator) NOT VALID; CREATE TABLE h (name text REFERENCES groups (name)); INSERT INTO h VALUES ('old')",
		"reading a group": "ALTER TABLE groups RENAME TO other",
		"saving a user":   "ALTER TABLE users ADD CHECK (NOT administrator) NOT VALID",
		"reading a user":  "ALTER TABLE users RENAME TO other",
	} {
		url := testdb.New(t)
		s := open(t, url)
		putGroup(t, s, "old", store.Rights{Administrator: true})
		putGroup(t, s, "new", store.Rights{Administrator: true})
		execute(t, url, statement)
		if name != "saving a user" {
			if _, err := s.PutGroup(t.Context(), "old", store.Rights{Administrator: true, Roles: map[string]store.Role{"a": "viewer"}}); err == nil {
				t.Errorf("%s: PutGroup succeeded", name)
			}
			if err := s.DeleteGroup(t.Context(), "old"); err == nil {
				t.Errorf("%s: DeleteGroup succeeded", name)
			}
		}
		if name == "saving a group" || name == "closing tokens" {
			continue
		}
		if err := s.AcceptExternalUser(t.Context(), person, code("x")); err == nil {
			t.Errorf("%s: AcceptExternalUser succeeded", name)
		}
	}
}
