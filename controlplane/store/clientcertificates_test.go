package store_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/testcert"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func issue(t *testing.T, s *store.Store, name string, lifetime time.Duration) (store.ClientCertificate, string) {
	t.Helper()
	public, _ := certificates.NewKeyPair()
	saved, content, err := s.IssueClientCertificate(store.WithAuthor(t.Context(), "ada"), "shop", store.WantedClientCertificate{Name: name, Public: public, Lifetime: lifetime})
	if err != nil {
		t.Fatal(err)
	}
	return saved, content
}

func authority(t *testing.T, s *store.Store, replace bool) store.ClientAuthority {
	t.Helper()
	created, err := s.CreateClientAuthority(t.Context(), "shop", replace)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func check(t *testing.T, s *store.Store, authorities *string) {
	t.Helper()
	if _, err := s.UpdateWorkspace(t.Context(), "shop", func(w *store.Settings) { w.ClientAuthorities = authorities }); err != nil {
		t.Fatal(err)
	}
}

func published(t *testing.T, s *store.Store) string {
	t.Helper()
	snapshot, err := s.LatestSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return string(snapshot.Body)
}

func serials(t *testing.T, s *store.Store) []string {
	t.Helper()
	list, err := s.ClientCertificates(t.Context(), "shop")
	if err != nil {
		t.Fatal(err)
	}
	found := make([]string, 0, len(list))
	for _, c := range list {
		found = append(found, c.Serial)
	}
	return found
}

func TestIssuedCertificates(t *testing.T) {
	s, ctx := shop(t, testdb.New(t), keyring.Generate()), t.Context()
	if none, err := s.ClientAuthority(ctx, "shop"); none != nil || err != nil {
		t.Fatalf("%+v, %v", none, err)
	}
	created := authority(t, s, false)
	if found, err := s.ClientAuthority(ctx, "shop"); err != nil || found.Certificate != created.Certificate || found.Used {
		t.Errorf("%+v, %v", found, err)
	}
	if _, err := s.CreateClientAuthority(ctx, "shop", false); !errors.Is(err, store.ErrConflict) {
		t.Errorf("got %v", err)
	}
	if _, err := s.CreateClientAuthority(ctx, "none", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	old, _ := issue(t, s, "partner", time.Hour)
	renewed, _ := issue(t, s, "partner", 48*time.Hour)
	bank, _ := issue(t, s, "bank", time.Hour)
	if got := serials(t, s); len(got) != 3 || got[0] != bank.Serial || old.CreatedBy != "ada" {
		t.Errorf("got %v, %+v", got, old)
	}

	// Nothing needs these certificates before the workspace asks for them.
	if hosts, err := s.HostCertificates(ctx); err != nil || len(hosts) != 0 {
		t.Errorf("%+v, %v", hosts, err)
	}
	check(t, s, &created.Certificate)
	hosts, err := s.HostCertificates(ctx)
	if err != nil || len(hosts) != 2 || hosts[0].Client != "bank" || hosts[1].Client != "partner" || !hosts[1].Issued || !hosts[1].NotAfter.Equal(renewed.NotAfter) || hosts[1].NotBefore.IsZero() {
		t.Errorf("%+v, %v", hosts, err)
	}
	if err := s.DeleteClientAuthority(ctx, "shop"); !errors.Is(err, store.ErrAuthorityInUse) {
		t.Errorf("got %v", err)
	}
	check(t, s, nil)
	if err := s.DeleteClientAuthority(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteClientAuthority(ctx, "shop"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if got := serials(t, s); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestRevokeIssuedCertificates(t *testing.T) {
	url := testdb.New(t)
	s, ctx := shop(t, url, keyring.Generate()), t.Context()
	created, own := authority(t, s, false), testcert.NewAuthority(t, "Own", nil).PEM
	both, lists := own+created.Certificate, "OWN LIST\n"
	if _, err := s.UpdateWorkspace(ctx, "shop", func(w *store.Settings) { w.ClientAuthorities, w.ClientRevocations = &both, &lists }); err != nil {
		t.Fatal(err)
	}
	stolen, _ := issue(t, s, "stolen", time.Hour)
	if err := s.RevokeClientCertificate(ctx, "shop", stolen.Serial); err != nil {
		t.Fatal(err)
	}
	if body := published(t, s); !strings.Contains(body, `"client_revocations":{"shop":"OWN LIST\n-----BEGIN X509 CRL`) || !strings.Contains(body, `"format":3`) {
		t.Errorf("the gateways do not know: %s", body)
	}
	if err := s.RevokeClientCertificate(ctx, "shop", stolen.Serial); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if list, err := s.ClientCertificates(ctx, "shop"); err != nil || len(list) != 1 || list[0].RevokedAt == nil {
		t.Errorf("%+v, %v", list, err)
	}

	// An expired certificate leaves the list, with the revoked ones that have expired.
	gone, _ := issue(t, s, "gone", time.Hour)
	other, _ := issue(t, s, "other", time.Hour)
	execute(t, url, "UPDATE client_certificates SET not_after = now() WHERE serial <> '"+other.Serial+"'")
	before := published(t, s)
	if err := s.RevokeClientCertificate(ctx, "shop", gone.Serial); err != nil || published(t, s) != before {
		t.Errorf("an expired certificate changes the gateways: %v", err)
	}
	if err := s.RevokeClientCertificate(ctx, "shop", other.Serial); err != nil {
		t.Fatal(err)
	}
	if got := serials(t, s); !slices.Equal(got, []string{other.Serial}) {
		t.Errorf("got %v", got)
	}

	// Without the check, the gateways need no list. With another authority, neither.
	check(t, s, &own)
	if strings.Contains(published(t, s), "X509 CRL") {
		t.Error("the gateways receive the list of an authority that they do not know")
	}
	check(t, s, &both)
	replaced := authority(t, s, true)
	if body := published(t, s); strings.Contains(body, "X509 CRL") || !replaced.Used {
		t.Errorf("got %+v, %s", replaced, body)
	}
	workspace, err := s.Workspace(ctx, "shop")
	if err != nil || *workspace.ClientAuthorities != own+replaced.Certificate {
		t.Errorf("%+v, %v", workspace, err)
	}
	if got := serials(t, s); len(got) != 0 {
		t.Errorf("got %v", got)
	}

	entries, err := s.Audit(ctx, store.AuditFilter{Kind: "client_certificate", Name: "stolen", Limit: 5})
	if err != nil || len(entries) != 2 || entries[0].Action != "delete" || entries[1].Author != "ada" {
		t.Errorf("%+v, %v", entries, err)
	}
	entries, err = s.Audit(ctx, store.AuditFilter{Kind: "client_authority", Limit: 5})
	if err != nil || len(entries) != 2 || entries[0].Action != "update" || strings.Contains(string(entries[1].After), "PRIVATE KEY") {
		t.Errorf("%+v, %v", entries, err)
	}
}

func TestAuthorityOfAnotherWorkspace(t *testing.T) {
	s, ctx := shop(t, testdb.New(t), keyring.Generate()), t.Context()
	first := authority(t, s, false)
	if _, err := s.CreateWorkspace(ctx, "outlet", store.Settings{Hosts: []string{"c.test"}, ClientAuthorities: &first.Certificate}); err != nil {
		t.Fatal(err)
	}
	stolen, _ := issue(t, s, "stolen", time.Hour)
	lost, _ := issue(t, s, "lost", time.Hour)
	errs := make(chan error)
	for _, c := range []store.ClientCertificate{stolen, lost} {
		go func() { errs <- s.RevokeClientCertificate(ctx, "shop", c.Serial) }()
	}
	if err := errors.Join(<-errs, <-errs); err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		Lists map[string]string `json:"client_revocations"`
	}
	if err := json.Unmarshal([]byte(published(t, s)), &snapshot); err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(snapshot.Lists["outlet"]))
	if block == nil || len(snapshot.Lists) != 1 {
		t.Fatalf("the other workspace accepts the revoked clients: %v", snapshot.Lists)
	}
	if list, err := x509.ParseRevocationList(block.Bytes); err != nil || len(list.RevokedCertificateEntries) != 2 {
		t.Errorf("got %+v, %v", list, err)
	}
	// Without the workspace of the authority, nothing would remember what it revoked.
	if err := s.DeleteWorkspace(ctx, "shop"); !errors.Is(err, store.ErrAuthorityInUse) {
		t.Errorf("got %v", err)
	}
	if err := s.DeleteClientAuthority(ctx, "shop"); !errors.Is(err, store.ErrAuthorityInUse) {
		t.Errorf("got %v", err)
	}
	next := authority(t, s, true)
	if outlet, err := s.Workspace(ctx, "outlet"); err != nil || *outlet.ClientAuthorities != next.Certificate {
		t.Errorf("the other workspace keeps the former authority: %+v, %v", outlet, err)
	}

	// A workspace that comes back with the same name starts without authority.
	if err := s.DeleteWorkspace(ctx, "outlet"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorkspace(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWorkspace(ctx, "shop", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	if found, err := s.ClientAuthority(ctx, "shop"); found != nil || err != nil {
		t.Errorf("%+v, %v", found, err)
	}
}

// A form that was open before the change, or an old script, may send it again.
func TestRetiredAuthoritiesDoNotComeBack(t *testing.T) {
	s, ctx := shop(t, testdb.New(t), keyring.Generate()), t.Context()
	own, retired := testcert.NewAuthority(t, "Own", nil).PEM, map[string]string{}
	retired["replaced"] = authority(t, s, false).Certificate
	check(t, s, new(retired["replaced"]))
	retired["deleted"] = authority(t, s, true).Certificate
	check(t, s, nil)
	if err := s.DeleteClientAuthority(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	retired["gone with its workspace"] = authority(t, s, false).Certificate
	if err := s.DeleteWorkspace(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	var invalid *config.ValidationError
	for name, certificate := range retired {
		both := own + certificate
		if _, err := s.CreateWorkspace(ctx, "shop", store.Settings{ClientAuthorities: &both}); !errors.As(err, &invalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := s.CreateWorkspace(ctx, "shop", store.Settings{ClientAuthorities: &own}); err != nil {
		t.Fatal(err)
	}
	current := own + authority(t, s, false).Certificate
	check(t, s, &current)
	for name, certificate := range retired {
		_, err := s.UpdateWorkspace(ctx, "shop", func(w *store.Settings) { w.ClientAuthorities = &certificate })
		if !errors.As(err, &invalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestIssuerKeys(t *testing.T) {
	url, first, second := testdb.New(t), keyring.Generate(), keyring.Generate()
	s, ctx := shop(t, url, first), t.Context()
	want := store.WantedClientCertificate{Name: "a", Lifetime: time.Hour}
	want.Public, _ = certificates.NewKeyPair()
	if _, _, err := s.IssueClientCertificate(ctx, "shop", want); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	authority(t, s, false)
	saved, _ := issue(t, s, "a", time.Hour)

	// A new key takes over, then the first one is not needed.
	shop(t, url, slices.Concat(second, first))
	if _, _, err := shop(t, url, second).IssueClientCertificate(ctx, "shop", want); err != nil {
		t.Error(err)
	}
	lost := shop(t, url, keyring.Generate())
	if _, _, err := lost.IssueClientCertificate(ctx, "shop", want); !errors.Is(err, store.ErrUnreadableAuthority) {
		t.Errorf("got %v", err)
	}
	if err := lost.RevokeClientCertificate(ctx, "shop", saved.Serial); !errors.Is(err, store.ErrUnreadableAuthority) {
		t.Errorf("got %v", err)
	}
	if err := lost.UseKeys(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lost.IssueClientCertificate(ctx, "shop", want); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}
	if _, err := lost.CreateClientAuthority(ctx, "shop", true); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}
	// The way out when the key is lost.
	authority(t, shop(t, url, keyring.Generate()), true)
}

func TestClientCertificatesNeedTheDatabase(t *testing.T) {
	want := store.WantedClientCertificate{Name: "a", Lifetime: time.Hour}
	want.Public, _ = certificates.NewKeyPair()
	var saved store.ClientCertificate
	operations := map[string]func(context.Context, *store.Store) error{
		"authority": func(ctx context.Context, s *store.Store) error { _, err := s.ClientAuthority(ctx, "shop"); return err },
		"create": func(ctx context.Context, s *store.Store) error {
			_, err := s.CreateClientAuthority(ctx, "shop", true)
			return err
		},
		"delete": func(ctx context.Context, s *store.Store) error { return s.DeleteClientAuthority(ctx, "shop") },
		"list": func(ctx context.Context, s *store.Store) error {
			_, err := s.ClientCertificates(ctx, "shop")
			return err
		},
		"issue": func(ctx context.Context, s *store.Store) error {
			_, _, err := s.IssueClientCertificate(ctx, "shop", want)
			return err
		},
		"revoke": func(ctx context.Context, s *store.Store) error {
			return s.RevokeClientCertificate(ctx, "shop", saved.Serial)
		},
		"hosts":   func(ctx context.Context, s *store.Store) error { _, err := s.HostCertificates(ctx); return err },
		"removal": func(ctx context.Context, s *store.Store) error { return s.DeleteWorkspace(ctx, "shop") },
		"workspace": func(ctx context.Context, s *store.Store) error {
			_, err := s.UpdateWorkspace(ctx, "shop", func(w *store.Settings) { w.Hosts = append(w.Hosts, "c.test") })
			return err
		},
	}
	for _, c := range []struct {
		statement string
		fails     []string
	}{
		{"ALTER TABLE client_issuers RENAME TO other", []string{"authority", "create", "delete", "issue", "hosts", "workspace", "removal"}},
		{"ALTER TABLE retired_client_issuers RENAME TO other", []string{"create", "delete", "workspace", "removal"}},
		{"ALTER TABLE client_certificates RENAME TO other", []string{"list", "issue", "revoke", "hosts"}},
		{"ALTER TABLE client_certificates RENAME COLUMN revoked_at TO other", []string{"list", "revoke"}},
		{"ALTER TABLE client_issuers RENAME COLUMN revocation_number TO other", []string{"revoke"}},
		{"ALTER TABLE client_issuers DROP COLUMN revocations CASCADE", []string{"revoke", "workspace"}},
		{"ALTER TABLE client_issuers RENAME COLUMN private_key TO other", []string{"create", "issue", "revoke"}},
		{"ALTER TABLE entities RENAME TO other", []string{"create", "delete", "revoke"}},
		{"ALTER TABLE audit_log RENAME TO other", []string{"create", "issue", "revoke"}},
		{"DROP SEQUENCE snapshot_version CASCADE", []string{"create", "delete", "revoke"}},
	} {
		url := testdb.New(t)
		s := shop(t, url, keyring.Generate())
		authority(t, s, false)
		saved, _ = issue(t, s, "a", time.Hour)
		execute(t, url, c.statement)
		for _, name := range c.fails {
			if err := operations[name](t.Context(), s); err == nil {
				t.Errorf("%s: %s does not fail", c.statement, name)
			}
		}
	}
}
