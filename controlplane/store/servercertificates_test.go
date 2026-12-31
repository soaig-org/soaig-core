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
	"github.com/soaig-org/soaig-core/internal/testdb"
)

// serve gives the service orders to the workspace shop.
func serve(t *testing.T, s *store.Store, host, extra string) error {
	t.Helper()
	spec := json.RawMessage(`{"host":"` + host + `","protocol":"https"` + extra + `}`)
	_, err := s.Put(t.Context(), config.Entity{Workspace: "shop", Kind: config.KindService, Name: "orders", Spec: spec})
	return err
}

const trusting = `,"workspace_authority":true`

func serverAuthority(t *testing.T, s *store.Store, replace bool) string {
	t.Helper()
	created, err := s.CreateServerAuthority(t.Context(), "shop", replace)
	if err != nil {
		t.Fatal(err)
	}
	return created.Certificate
}

func issueServer(t *testing.T, s *store.Store, lifetime time.Duration) (store.ServerCertificate, string) {
	t.Helper()
	public, _ := certificates.NewKeyPair()
	saved, content, err := s.IssueServerCertificate(store.WithAuthor(t.Context(), "ada"), "shop", store.WantedServerCertificate{Service: "orders", Public: public, Lifetime: lifetime})
	if err != nil {
		t.Fatal(err)
	}
	return saved, content
}

// received is what the gateways know of the first service.
func received(t *testing.T, s *store.Store) (service config.SnapshotService, format int) {
	t.Helper()
	var snapshot struct {
		Format   int                      `json:"format"`
		Services []config.SnapshotService `json:"services"`
	}
	if err := json.Unmarshal([]byte(published(t, s)), &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot.Services[0], snapshot.Format
}

func TestServerCertificates(t *testing.T) {
	s, ctx := shop(t, testdb.New(t), keyring.Generate()), t.Context()
	var invalid *config.ValidationError
	if err := serve(t, s, "orders.internal", trusting); !errors.As(err, &invalid) || invalid.Problems[0].Path != "workspace_authority" {
		t.Errorf("a service trusts an authority that does not exist: %v", err)
	}
	if none, err := s.ServerAuthorities(ctx, "shop"); err != nil || none.Current != nil || none.Former != nil || none.Used {
		t.Errorf("%+v, %v", none, err)
	}
	first := serverAuthority(t, s, false)
	if err := serve(t, s, "orders.internal", trusting); err != nil {
		t.Fatal(err)
	}
	if got, format := received(t, s); got.Authorities != first || got.WorkspaceAuthority || got.Revocations != "" || format != 2 {
		t.Errorf("format %d, %+v", format, got)
	}
	if found, err := s.ServerAuthorities(ctx, "shop"); err != nil || !found.Used || found.Current.Certificate != first {
		t.Errorf("%+v, %v", found, err)
	}

	issueServer(t, s, 24*time.Hour)
	saved, content := issueServer(t, s, 48*time.Hour)
	block, _ := pem.Decode([]byte(content))
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Host != "orders.internal" || saved.CreatedBy != "ada" || leaf.VerifyHostname("orders.internal") != nil || !slices.Equal(leaf.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}) {
		t.Errorf("%+v, %v", saved, leaf.DNSNames)
	}
	if list, err := s.ServerCertificates(ctx, "shop"); err != nil || len(list) != 2 {
		t.Errorf("%+v, %v", list, err)
	}
	if hosts, err := s.HostCertificates(ctx); err != nil || len(hosts) != 1 || hosts[0].Service != "orders" || !hosts[0].NotAfter.Equal(saved.NotAfter) {
		t.Errorf("%+v, %v", hosts, err)
	}
	// This certificate is for the previous host.
	if err := serve(t, s, "other.internal", trusting); err != nil {
		t.Fatal(err)
	}
	if hosts, err := s.HostCertificates(ctx); err != nil || len(hosts) != 0 {
		t.Errorf("%+v, %v", hosts, err)
	}

	if err := s.DeleteServerAuthority(ctx, "shop"); !errors.Is(err, store.ErrServerAuthorityInUse) {
		t.Errorf("got %v", err)
	}
	if err := serve(t, s, "orders.internal", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteServerAuthority(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteServerAuthority(ctx, "shop"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if list, err := s.ServerCertificates(ctx, "shop"); err != nil || len(list) != 0 {
		t.Errorf("%+v, %v", list, err)
	}
}

func TestReplaceTheServerAuthority(t *testing.T) {
	s, ctx := shop(t, testdb.New(t), keyring.Generate()), t.Context()
	first := serverAuthority(t, s, false)
	if err := serve(t, s, "orders.internal", trusting); err != nil {
		t.Fatal(err)
	}
	stolen, _ := issueServer(t, s, time.Hour)
	if _, err := s.CreateServerAuthority(ctx, "shop", false); !errors.Is(err, store.ErrConflict) {
		t.Errorf("got %v", err)
	}
	if err := s.RemoveFormerServerAuthority(ctx, "shop"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	second := serverAuthority(t, s, true)
	if got, _ := received(t, s); got.Authorities != second+first {
		t.Error("the servers must change their certificates before the gateways refuse the former ones")
	}
	if _, err := s.CreateServerAuthority(ctx, "shop", true); !errors.Is(err, store.ErrFormerAuthority) {
		t.Errorf("got %v", err)
	}
	kept, _ := issueServer(t, s, time.Hour)
	if list, err := s.ServerCertificates(ctx, "shop"); err != nil || len(list) != 2 || list[0].Former || !list[1].Former {
		t.Errorf("%+v, %v", list, err)
	}

	// Each authority has its own list.
	for i, serial := range []string{stolen.Serial, kept.Serial} {
		if err := s.RevokeServerCertificate(ctx, "shop", serial); err != nil {
			t.Fatal(err)
		}
		if got, format := received(t, s); strings.Count(got.Revocations, "BEGIN X509 CRL") != i+1 || format != 4 {
			t.Errorf("format %d, %s", format, got.Revocations)
		}
	}
	if err := s.RevokeServerCertificate(ctx, "shop", kept.Serial); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if err := s.RemoveFormerServerAuthority(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	if got, _ := received(t, s); got.Authorities != second || strings.Count(got.Revocations, "BEGIN X509 CRL") != 1 {
		t.Errorf("%+v", got)
	}
	entries, err := s.Audit(ctx, store.AuditFilter{Kind: "server_authority", Limit: 5})
	if err != nil || len(entries) != 3 || entries[1].Action != "update" || strings.Contains(string(entries[1].After), "PRIVATE KEY") {
		t.Errorf("%+v, %v", entries, err)
	}
	entries, err = s.Audit(ctx, store.AuditFilter{Kind: "server_certificate", Name: "orders", Limit: 5})
	if err != nil || len(entries) != 4 {
		t.Errorf("%+v, %v", entries, err)
	}
}

// A service may name an authority of Soaig itself, even the one of another workspace.
func TestLentServerAuthority(t *testing.T) {
	s, ctx := shop(t, testdb.New(t), keyring.Generate()), t.Context()
	first := serverAuthority(t, s, false)
	if err := serve(t, s, "orders.internal", ""); err != nil {
		t.Fatal(err)
	}
	stolen, _ := issueServer(t, s, time.Hour)
	if _, err := s.CreateWorkspace(ctx, "outlet", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	lend := func(authorities string) error {
		// People also copy what surrounds a certificate.
		spec, _ := json.Marshal(map[string]string{"host": "orders.internal", "protocol": "https", "authorities": "# shop\n" + authorities})
		_, err := s.Put(ctx, config.Entity{Workspace: "outlet", Kind: config.KindService, Name: "orders", Spec: spec})
		return err
	}
	if err := lend(first); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeServerCertificate(ctx, "shop", stolen.Serial); err != nil {
		t.Fatal(err)
	}
	if got, format := received(t, s); got.Workspace != "outlet" || strings.Count(got.Revocations, "BEGIN X509 CRL") != 1 || format != 4 {
		t.Errorf("the other workspace accepts a revoked server: format %d, %+v", format, got)
	}

	second := serverAuthority(t, s, true)
	refused := func(what string, err error) {
		t.Helper()
		var invalid *config.ValidationError
		if !errors.As(err, &invalid) || invalid.Problems[0].Path != "authorities" {
			t.Errorf("%s: got %v", what, err)
		}
	}
	refused("removing a former authority in use", s.RemoveFormerServerAuthority(ctx, "shop"))
	if err := lend(second); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveFormerServerAuthority(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	refused("naming a removed authority", lend(first))
	refused("deleting an authority in use", s.DeleteServerAuthority(ctx, "shop"))
	if err := s.Delete(ctx, "shop", config.KindService, "orders"); err != nil {
		t.Fatal(err)
	}
	refused("deleting the workspace of an authority in use", s.DeleteWorkspace(ctx, "shop"))
	if err := s.Delete(ctx, "outlet", config.KindService, "orders"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorkspace(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	refused("naming the authority of a workspace that is gone", lend(second))
}

func TestExpiredServerCertificates(t *testing.T) {
	url := testdb.New(t)
	s, ctx := shop(t, url, keyring.Generate()), t.Context()
	serverAuthority(t, s, false)
	if err := serve(t, s, "192.0.2.7", trusting); err != nil {
		t.Fatal(err)
	}
	first, _ := issueServer(t, s, time.Hour)
	execute(t, url, "UPDATE server_certificates SET not_after = now()")
	before := published(t, s)
	if err := s.RevokeServerCertificate(ctx, "shop", first.Serial); err != nil || published(t, s) != before {
		t.Errorf("an expired certificate changes the gateways: %v", err)
	}
	issueServer(t, s, time.Hour)
	execute(t, url, "UPDATE server_certificates SET not_after = now()")
	last, _ := issueServer(t, s, time.Hour)
	if list, err := s.ServerCertificates(ctx, "shop"); err != nil || len(list) != 1 || list[0].Serial != last.Serial {
		t.Errorf("%+v, %v", list, err)
	}
}

func TestServerIssuerKeys(t *testing.T) {
	url, first, second := testdb.New(t), keyring.Generate(), keyring.Generate()
	s, ctx := shop(t, url, first), t.Context()
	want := store.WantedServerCertificate{Service: "orders", Lifetime: time.Hour}
	want.Public, _ = certificates.NewKeyPair()
	issue := func(s *store.Store) error { _, _, err := s.IssueServerCertificate(ctx, "shop", want); return err }
	if err := issue(s); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("without service: got %v", err)
	}
	if err := serve(t, s, "orders.internal", ""); err != nil {
		t.Fatal(err)
	}
	if err := issue(s); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("without authority: got %v", err)
	}
	if _, err := s.CreateServerAuthority(ctx, "none", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	serverAuthority(t, s, false)
	shop(t, url, slices.Concat(second, first))
	if err := issue(shop(t, url, second)); err != nil {
		t.Errorf("after a change of encryption.key: %v", err)
	}
	lost := shop(t, url, keyring.Generate())
	if err := issue(lost); !errors.Is(err, store.ErrUnreadableAuthority) {
		t.Errorf("got %v", err)
	}
	if err := lost.UseKeys(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := lost.CreateServerAuthority(ctx, "shop", true); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}
}

func TestServerCertificatesNeedTheDatabase(t *testing.T) {
	want := store.WantedServerCertificate{Service: "orders", Lifetime: time.Hour}
	want.Public, _ = certificates.NewKeyPair()
	var saved store.ServerCertificate
	operations := map[string]func(context.Context, *store.Store) error{
		"authorities": func(ctx context.Context, s *store.Store) error {
			_, err := s.ServerAuthorities(ctx, "shop")
			return err
		},
		"create": func(ctx context.Context, s *store.Store) error {
			_, err := s.CreateServerAuthority(ctx, "shop", true)
			return err
		},
		"remove": func(ctx context.Context, s *store.Store) error { return s.DeleteWorkspace(ctx, "shop") },
		"list": func(ctx context.Context, s *store.Store) error {
			_, err := s.ServerCertificates(ctx, "shop")
			return err
		},
		"issue": func(ctx context.Context, s *store.Store) error {
			_, _, err := s.IssueServerCertificate(ctx, "shop", want)
			return err
		},
		"revoke": func(ctx context.Context, s *store.Store) error {
			return s.RevokeServerCertificate(ctx, "shop", saved.Serial)
		},
		"hosts": func(ctx context.Context, s *store.Store) error { _, err := s.HostCertificates(ctx); return err },
		"renewals": func(ctx context.Context, s *store.Store) error {
			_, err := s.ServerRenewals(ctx, "shop")
			return err
		},
		"renew": func(ctx context.Context, s *store.Store) error {
			_, _, err := s.CreateServerRenewal(ctx, "shop", "orders")
			return err
		},
		"withdraw": func(ctx context.Context, s *store.Store) error {
			return s.DeleteServerRenewal(ctx, "shop", "orders")
		},
		"secret": func(ctx context.Context, s *store.Store) error {
			_, err := s.RenewalSecret(ctx, "shop", "orders", "x")
			return err
		},
		"nonce": func(ctx context.Context, s *store.Store) error {
			nonce, err := s.NewRenewalNonce()
			if err != nil {
				return nil // another error than the one of the database
			}
			return s.UseRenewalNonce(ctx, nonce)
		},
		"order": func(ctx context.Context, s *store.Store) error {
			_, err := s.CreateRenewalOrder(ctx, store.RenewalAccount{Workspace: "shop", Service: "orders"}, "orders.internal")
			return err
		},
		"finish": func(ctx context.Context, s *store.Store) error {
			_, err := s.FinishRenewalOrder(ctx, store.RenewalAccount{Workspace: "shop", Service: "orders"}, "x", want.Public)
			return err
		},
		"publish": func(ctx context.Context, s *store.Store) error {
			_, err := s.UpdateWorkspace(ctx, "shop", func(w *store.Settings) { w.Hosts = append(w.Hosts, "c.test") })
			return err
		},
	}
	for _, c := range []struct {
		statement string
		fails     []string
	}{
		{"ALTER TABLE server_issuers RENAME TO other", []string{"authorities", "create", "list", "issue", "hosts", "publish"}},
		{"ALTER TABLE retired_server_issuers RENAME TO other", []string{"remove", "publish"}},
		{"ALTER TABLE server_certificates RENAME TO other", []string{"list", "issue", "revoke", "hosts"}},
		{"ALTER TABLE server_certificates RENAME COLUMN created_by TO other", []string{"issue"}},
		{"ALTER TABLE server_issuers RENAME COLUMN revocation_number TO other", []string{"revoke"}},
		{"ALTER TABLE server_issuers DROP COLUMN revocations", []string{"revoke", "publish"}},
		{"ALTER TABLE server_issuers RENAME COLUMN private_key TO other", []string{"create", "issue", "revoke"}},
		{"ALTER TABLE entities RENAME TO other", []string{"authorities", "issue", "revoke"}},
		{"ALTER TABLE server_renewals RENAME TO other", []string{"renewals", "renew", "withdraw", "secret", "order", "finish"}},
		{"ALTER TABLE renewal_nonces RENAME TO other", []string{"nonce"}},
		{"ALTER TABLE renewal_nonces RENAME COLUMN nonce TO other", []string{"nonce"}},
		{"ALTER TABLE renewal_orders RENAME TO other", []string{"order", "finish"}},
	} {
		url := testdb.New(t)
		s := shop(t, url, keyring.Generate())
		serverAuthority(t, s, false)
		if err := serve(t, s, "orders.internal", trusting); err != nil {
			t.Fatal(err)
		}
		saved, _ = issueServer(t, s, time.Hour)
		execute(t, url, c.statement)
		for _, name := range c.fails {
			if err := operations[name](t.Context(), s); err == nil {
				t.Errorf("%s: %s does not fail", c.statement, name)
			}
		}
	}
}

func TestServerRenewals(t *testing.T) {
	url, first, second := testdb.New(t), keyring.Generate(), keyring.Generate()
	s, ctx := shop(t, url, first), t.Context()
	renew := func(s *store.Store) error { _, _, err := s.CreateServerRenewal(ctx, "shop", "orders"); return err }
	if err := serve(t, s, "orders.internal", ""); err != nil {
		t.Fatal(err)
	}
	if err := renew(s); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("without authority: got %v", err)
	}
	serverAuthority(t, s, false)
	created, secret, err := s.CreateServerRenewal(store.WithAuthor(ctx, "ada"), "shop", "orders")
	if err != nil {
		t.Fatal(err)
	}
	if err := renew(s); !errors.Is(err, store.ErrConflict) {
		t.Errorf("twice: got %v", err)
	}
	if list, err := s.ServerRenewals(ctx, "shop"); err != nil || len(list) != 1 || list[0].CreatedBy != "ada" || list[0].KeyID != created.KeyID {
		t.Errorf("%+v, %v", list, err)
	}

	// The secret and the nonces follow a change of encryption.key.
	nonce, err := s.NewRenewalNonce()
	if err != nil {
		t.Fatal(err)
	}
	s = shop(t, url, slices.Concat(second, first))
	if err := s.UseRenewalNonce(ctx, nonce); err != nil {
		t.Error(err)
	}
	s = shop(t, url, second)
	if found, err := s.RenewalSecret(ctx, "shop", "orders", created.KeyID); err != nil || !slices.Equal(found, secret) {
		t.Errorf("the secret is lost: %v", err)
	}
	if err := s.UseRenewalNonce(ctx, nonce); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a nonce of an unknown key: got %v", err)
	}
	entries, err := s.Audit(ctx, store.AuditFilter{Kind: "server_renewal", Limit: 5})
	if err != nil || len(entries) != 1 || strings.Contains(string(entries[0].After), "secret") {
		t.Errorf("%+v, %v", entries, err)
	}

	// A service that comes back with the same name starts without secret.
	if err := s.Delete(ctx, "shop", config.KindService, "orders"); err != nil {
		t.Fatal(err)
	}
	if err := serve(t, s, "orders.internal", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteServerRenewal(ctx, "shop", "orders"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if err := renew(s); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteServerRenewal(ctx, "shop", "orders"); err != nil {
		t.Error(err)
	}

	if err := s.UseKeys(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := renew(s); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}
	if _, err := s.NewRenewalNonce(); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}
}
