package store_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func openSignUp(t *testing.T, s *store.Store, change func(*store.SignUp)) {
	t.Helper()
	wanted := store.SignUp{Enabled: true, EmailDomains: []string{"example.com"}, HostDomain: "apis.example.com"}
	if change != nil {
		change(&wanted)
	}
	if err := s.PutSignUp(t.Context(), wanted); err != nil {
		t.Fatal(err)
	}
}

// request asks for the link of Ann, and returns the subject of the email that leaves, if any.
func request(t *testing.T, s *store.Store, hash string) string {
	const address = "ann@example.com"
	t.Helper()
	err := s.RequestSignUp(t.Context(), hash, store.Email{Recipient: address, Subject: "link"}, store.Email{Recipient: address, Subject: "known"})
	if err != nil {
		t.Fatal(err)
	}
	email, err := s.TakeEmail(t.Context())
	if errors.Is(err, store.ErrNotFound) {
		return ""
	}
	if err != nil || email.Recipient != address {
		t.Fatalf("%+v, %v", email, err)
	}
	if err := s.DeleteEmail(t.Context(), email.ID); err != nil {
		t.Fatal(err)
	}
	return email.Subject
}

func TestSignUpGivesAnAccountAndAWorkspace(t *testing.T) {
	s := open(t, testdb.New(t))
	if closed, err := s.SignUp(t.Context()); err != nil || closed.Enabled || closed.EmailDomains == nil {
		t.Errorf("%+v, %v", closed, err)
	}
	if _, err := s.PutCluster(t.Context(), "shared", config.SnapshotCluster{Workspaces: []string{"default"}}); err != nil {
		t.Fatal(err)
	}
	cluster := "shared"
	openSignUp(t, s, func(w *store.SignUp) { w.Plugins, w.Cluster = []string{"key-auth"}, &cluster })
	if sent := request(t, s, "h1"); sent != "link" {
		t.Errorf("sent %q", sent)
	}
	if err := s.AcceptSignUp(t.Context(), "h1", "ann", store.Profile{FirstName: "Ann", Email: "other@example.com"}, "x"); err != nil {
		t.Fatal(err)
	}

	user, err := s.User(t.Context(), "ann")
	if err != nil || user.Administrator || len(user.Roles) != 1 || user.In("ann") != store.RoleEditor || user.Email != "ann@example.com" {
		t.Errorf("%+v, %v", user, err)
	}
	workspace, err := s.Workspace(t.Context(), "ann")
	if err != nil || !slices.Equal(workspace.Hosts, []string{"ann.apis.example.com"}) || !slices.Equal(workspace.Plugins, []string{"key-auth"}) ||
		workspace.Manager == nil || *workspace.Manager != "ann" {
		t.Errorf("%+v, %v", workspace, err)
	}
	if served, err := s.Cluster(t.Context(), "shared"); err != nil || !slices.Equal(served.Workspaces, []string{"ann", "default"}) {
		t.Errorf("%+v, %v", served, err)
	}
	trace, err := s.Audit(t.Context(), store.AuditFilter{Author: "ann", Limit: 10})
	if err != nil || len(trace) != 2 || strings.Contains(string(trace[0].After)+string(trace[1].After), "@") {
		t.Errorf("%+v, %v", trace, err)
	}
	if err := s.AcceptSignUp(t.Context(), "h1", "bob", store.Profile{}, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a link works twice: %v", err)
	}
	if sent := request(t, s, "h2"); sent != "known" {
		t.Errorf("sent %q", sent)
	}
	if err := s.AcceptSignUp(t.Context(), "h2", "ann2", store.Profile{}, "x"); !errors.Is(err, store.ErrEmailTaken) {
		t.Errorf("an address has two accounts: %v", err)
	}
}

func TestSignUpRefusesATakenName(t *testing.T) {
	s := open(t, testdb.New(t))
	openSignUp(t, s, nil)
	if _, err := s.CreateUser(t.Context(), "bob", store.Profile{}, store.Rights{}, "x"); err != nil {
		t.Fatal(err)
	}
	// The host of "shop" already leads somewhere.
	if _, err := s.Create(t.Context(), service(t, "shop", "shop.internal")); err != nil {
		t.Fatal(err)
	}
	route := entity(t, "default", config.KindRoute, `{"name":"shop","service":"shop","hosts":["shop.apis.example.com"]}`)
	if _, err := s.Create(t.Context(), route); err != nil {
		t.Fatal(err)
	}
	request(t, s, "h1")
	for _, name := range []string{"bob", "default", "shop"} {
		if err := s.AcceptSignUp(t.Context(), "h1", name, store.Profile{}, "x"); !errors.Is(err, store.ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.User(t.Context(), "shop"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a refusal leaves an account: %v", err)
	}
	if found, err := s.SignUpRequested(t.Context(), "h1"); err != nil || !found {
		t.Errorf("a refusal uses the link: %v, %v", found, err)
	}
	if err := s.AcceptSignUp(t.Context(), "h1", "ann", store.Profile{}, "x"); err != nil {
		t.Error(err)
	}
}

func TestSignUpFollowsTheSettings(t *testing.T) {
	s := open(t, testdb.New(t))
	openSignUp(t, s, nil)
	request(t, s, "h1")
	for name, change := range map[string]func(*store.SignUp){
		"closed":       func(w *store.SignUp) { w.Enabled = false },
		"other domain": func(w *store.SignUp) { w.EmailDomains = []string{"example.org"} },
	} {
		openSignUp(t, s, change)
		if err := s.AcceptSignUp(t.Context(), "h1", "ann", store.Profile{}, "x"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	missing := "missing"
	if err := s.PutSignUp(t.Context(), store.SignUp{EmailDomains: []string{}, Cluster: &missing}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a missing cluster is accepted: %v", err)
	}
}

func TestSignUpLinksDoNotFloodAndExpire(t *testing.T) {
	url := testdb.New(t)
	s := open(t, url)
	openSignUp(t, s, nil)
	request(t, s, "h1")
	if sent := request(t, s, "h2"); sent != "" {
		t.Errorf("%q is sent at once", sent)
	}
	if found, _ := s.SignUpRequested(t.Context(), "h1"); !found {
		t.Error("the first link must still work")
	}
	execute(t, url, "UPDATE sign_up_requests SET requested_at = now() - interval '6 minutes'")
	if sent := request(t, s, "h3"); sent != "link" {
		t.Errorf("sent %q", sent)
	}
	if found, _ := s.SignUpRequested(t.Context(), "h1"); found {
		t.Error("the last link replaces the first")
	}
	execute(t, url, "UPDATE sign_up_requests SET requested_at = now() - interval '61 minutes'")
	if found, _ := s.SignUpRequested(t.Context(), "h3"); found {
		t.Error("a link works after an hour")
	}
	if err := s.AcceptSignUp(t.Context(), "h3", "ann", store.Profile{}, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an old link is accepted: %v", err)
	}

	execute(t, url, "INSERT INTO sign_up_requests (email, hash) SELECT n || '@example.com', 'x' || n FROM generate_series(1, 500) n")
	err := s.RequestSignUp(t.Context(), "h4", store.Email{Recipient: "bob@example.com"}, store.Email{})
	if !errors.Is(err, store.ErrTooManySignUps) {
		t.Errorf("%v", err)
	}
}

// Each statement may fail: nothing is half done, and the error is told.
func TestSignUpWithoutItsTables(t *testing.T) {
	calls := map[string]func(context.Context, *store.Store) error{
		"put": func(ctx context.Context, s *store.Store) error {
			return s.PutSignUp(ctx, store.SignUp{EmailDomains: []string{}})
		},
		"request": func(ctx context.Context, s *store.Store) error {
			return s.RequestSignUp(ctx, "h2", store.Email{Recipient: "bob@example.com"}, store.Email{})
		},
		"accept": func(ctx context.Context, s *store.Store) error {
			return s.AcceptSignUp(ctx, "h1", "ann", store.Profile{}, "x")
		},
	}
	for i, test := range []struct{ call, statement string }{
		{"put", "DROP TABLE sign_up"},
		{"put", "ALTER TABLE sign_up ADD CHECK (enabled) NOT VALID"},
		{"request", "DROP TABLE sign_up_requests"},
		{"request", "ALTER TABLE sign_up_requests ADD CHECK (email = '') NOT VALID"},
		{"request", "ALTER TABLE users RENAME COLUMN email TO address"},
		{"request", "DROP TABLE emails"},
		{"accept", "DROP TABLE sign_up"},
		{"accept", "ALTER TABLE workspaces ADD CHECK (name = 'default')"},
	} {
		t.Run(fmt.Sprint(i, test.call), func(t *testing.T) {
			url := testdb.New(t)
			s := open(t, url)
			openSignUp(t, s, nil)
			request(t, s, "h1")
			execute(t, url, test.statement)
			if err := calls[test.call](t.Context(), s); err == nil || errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
				t.Errorf("%v", err)
			}
		})
	}
}
