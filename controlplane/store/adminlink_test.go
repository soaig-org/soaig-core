package store_test

import (
	"errors"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestAdminLink(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	expectUsers := func(expected bool) {
		t.Helper()
		if found, err := s.HasUsers(ctx); err != nil || found != expected {
			t.Errorf("somebody has an account: %v, %v", found, err)
		}
	}
	expectUsers(false)
	for _, hash := range []string{"first", "second"} {
		if err := s.CreateAdminLink(ctx, hash); err != nil {
			t.Fatal(err)
		}
	}
	for hash, expected := range map[string]bool{"first": false, "second": true} {
		if works, err := s.AdminLinkWorks(ctx, hash); err != nil || works != expected {
			t.Errorf("the %s link works: %v, %v", hash, works, err)
		}
	}
	if err := s.RevokeAdminLink(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	if err := s.UseAdminLink(ctx, "second", "ada", "hash"); err != nil {
		t.Fatal(err)
	}
	if err := s.UseAdminLink(ctx, "second", "bob", "hash"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a link works twice: %v", err)
	}
	if user, err := s.User(ctx, "ada"); err != nil || !user.Administrator {
		t.Errorf("%+v, %v", user, err)
	}
	expectUsers(true)

	if err := s.CreateAdminLink(ctx, "seen"); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAdminLink(ctx, "seen"); err != nil {
		t.Fatal(err)
	}
	if works, err := s.AdminLinkWorks(ctx, "seen"); err != nil || works {
		t.Errorf("a revoked link works: %v, %v", works, err)
	}
	if err := s.CreateAdminLink(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	execute(t, url, "UPDATE admin_link SET expires_at = now()")
	if err := s.UseAdminLink(ctx, "old", "bob", "hash"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an expired link works: %v", err)
	}
}

func TestAdminLinkOfAnExistingUser(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	if _, err := s.CreateUser(ctx, "ada", store.Profile{}, roles("default", store.RoleViewer), "lost"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutGroup(ctx, "team", store.Rights{Administrator: true}); err != nil {
		t.Fatal(err)
	}
	person := store.ExternalUser{Subject: "issuer 1", Name: "eve", Groups: []string{"team"}}
	if err := s.AcceptExternalUser(ctx, person, store.SignInCode{Hash: "code", Challenge: "challenge"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAdminLink(ctx, "link"); err != nil {
		t.Fatal(err)
	}
	if err := s.UseAdminLink(ctx, "link", "eve", "hash"); !errors.Is(err, store.ErrExternal) {
		t.Errorf("the link changes an account of the identity provider: %v", err)
	}
	if err := s.UseAdminLink(ctx, "link", "ada", "new"); err != nil {
		t.Errorf("a refused name used the link: %v", err)
	}
	found, err := s.Credentials(ctx, "ada")
	if err != nil || found.PasswordHash != "new" {
		t.Errorf("%+v, %v", found, err)
	}
	if user, err := s.User(ctx, "ada"); err != nil || !user.Administrator {
		t.Errorf("%+v, %v", user, err)
	}
}

func TestAdminLinkIsAtomic(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	if _, err := s.CreateUser(ctx, "ada", store.Profile{}, store.Rights{}, "hash"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAdminLink(ctx, "link"); err != nil {
		t.Fatal(err)
	}
	for _, breakage := range []string{
		"ALTER TABLE tokens RENAME TO other",
		"ALTER TABLE users ADD CHECK (NOT administrator)",
		"ALTER TABLE users RENAME TO people",
	} {
		execute(t, url, breakage)
		if err := s.UseAdminLink(ctx, "link", "ada", "new"); err == nil {
			t.Errorf("accepted after %q", breakage)
		}
		if works, err := s.AdminLinkWorks(ctx, "link"); err != nil || !works {
			t.Errorf("a failure used the link: %v, %v", works, err)
		}
	}
	execute(t, url, "DROP TABLE admin_link")
	if err := s.CreateAdminLink(ctx, "link"); err == nil {
		t.Error("a link is created without its table")
	}
	if err := s.UseAdminLink(ctx, "link", "ada", "new"); err == nil {
		t.Error("a link is used without its table")
	}
}
