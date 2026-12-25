package store_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

var ada = store.ExternalUser{Subject: "issuer 1", Name: "ada@example.com", FirstName: "Ada", Email: "Ada@example.com"}

func requestExternal(t *testing.T, s *store.Store, person store.ExternalUser, hash string) {
	t.Helper()
	if err := s.RequestExternalSignUp(t.Context(), person, code(hash)); err != nil {
		t.Fatal(err)
	}
}

func expectRole(t *testing.T, s *store.Store, workspace string, want store.Role) {
	t.Helper()
	if user, err := s.User(t.Context(), ada.Name); err != nil || !user.External || user.In(workspace) != want {
		t.Errorf("%+v, %v", user, err)
	}
}

func TestExternalSignUpGivesAWorkspaceThatStays(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	openSignUp(t, s, nil)
	requestExternal(t, s, ada, "h1")
	requestExternal(t, s, ada, "h2") // the last code replaces the first
	for _, c := range [][2]string{{"h1", "challenge"}, {"h2", "other"}} {
		if _, err := s.AcceptExternalSignUp(ctx, c[0], c[1], "ada"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if _, err := s.AcceptExternalSignUp(ctx, "h2", "challenge", "default"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("a taken name: %v", err)
	}
	if user, err := s.AcceptExternalSignUp(ctx, "h2", "challenge", "ada"); err != nil || user != ada.Name {
		t.Fatalf("%q, %v", user, err)
	}
	expectRole(t, s, "ada", store.RoleEditor)
	workspace, err := s.Workspace(ctx, "ada")
	if err != nil || workspace.Hosts[0] != "ada.apis.example.com" || *workspace.Manager != ada.Name {
		t.Errorf("%+v, %v", workspace, err)
	}
	if trace, err := s.Audit(ctx, store.AuditFilter{Author: ada.Name, Limit: 10}); err != nil || len(trace) != 2 {
		t.Errorf("%+v, %v", trace, err)
	}

	// The groups give their rights at each sign in, and leave the workspace open.
	putGroup(t, s, "team", store.Rights{Roles: map[string]store.Role{"default": store.RoleViewer, "ada": store.RoleNone}})
	for _, groups := range [][]string{nil, {"team"}} {
		person := ada
		person.Groups = groups
		if err := s.AcceptExternalUser(ctx, person, code(fmt.Sprint("x", groups))); err != nil {
			t.Fatal(err)
		}
		expectRole(t, s, "ada", store.RoleEditor)
	}
	expectRole(t, s, "default", store.RoleViewer)

	// Without the workspace, a person without group has no right any more. They may begin again.
	if err := s.DeleteWorkspace(ctx, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := s.AcceptExternalUser(ctx, ada, code("y")); !errors.Is(err, store.ErrNoRole) {
		t.Errorf("%v", err)
	}
	renamed := ada
	renamed.Name = "countess"
	requestExternal(t, s, renamed, "h3")
	if user, err := s.AcceptExternalSignUp(ctx, "h3", "challenge", "ada2"); err != nil || user != ada.Name {
		t.Errorf("%q, %v", user, err)
	}
	expectRole(t, s, "ada2", store.RoleEditor)
}

func TestExternalSignUpRefusals(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	if _, err := s.CreateUser(ctx, "bob", store.Profile{}, store.Rights{}, "x"); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestExternalSignUp(ctx, store.ExternalUser{Subject: "issuer 2", Name: "bob"}, code("h")); !errors.Is(err, store.ErrConflict) {
		t.Errorf("the name of another: %v", err)
	}
	requestExternal(t, s, ada, "h1")
	if _, err := s.AcceptExternalSignUp(ctx, "h1", "challenge", "ada"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("closed: %v", err)
	}
	openSignUp(t, s, nil)
	late := code("h2")
	late.ExpiresAt = time.Now().Add(-time.Second)
	if err := s.RequestExternalSignUp(ctx, ada, late); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptExternalSignUp(ctx, "h2", "challenge", "ada"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("late: %v", err)
	}
}

func TestExternalSignUpIsAtomic(t *testing.T) {
	for name, c := range map[string]struct {
		statement string
		signIn    bool // it fails too
	}{
		"no table":        {"DROP TABLE external_sign_ups", false},
		"no users":        {"ALTER TABLE users RENAME TO other", true},
		"no workspace":    {"ALTER TABLE users DROP COLUMN own_workspace", true},
		"no trace":        {"ALTER TABLE audit_log RENAME TO other", false},
		"no link to save": {"ALTER TABLE users ADD CHECK (own_workspace IS NULL)", false},
	} {
		t.Run(name, func(t *testing.T) {
			url := testdb.New(t)
			s := open(t, url)
			openSignUp(t, s, nil)
			requestExternal(t, s, ada, "h1")
			execute(t, url, c.statement)
			if _, err := s.AcceptExternalSignUp(t.Context(), "h1", "challenge", "ada"); err == nil {
				t.Error("accepted")
			}
			if err := s.AcceptExternalUser(t.Context(), ada, code("x")); c.signIn && (err == nil || errors.Is(err, store.ErrNoRole)) {
				t.Errorf("sign in: %v", err)
			}
			if _, err := s.Workspace(t.Context(), "ada"); !errors.Is(err, store.ErrNotFound) && name != "no users" {
				t.Errorf("a workspace stays: %v", err)
			}
			if name == "no table" || name == "no users" {
				if err := s.RequestExternalSignUp(t.Context(), ada, code("h2")); err == nil {
					t.Error("requested")
				}
			}
		})
	}
}
