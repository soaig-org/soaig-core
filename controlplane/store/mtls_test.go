package store_test

import (
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/testcert"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestClientCertificates(t *testing.T) {
	url, until := testdb.New(t), time.Now().Add(time.Hour).Truncate(time.Second)
	s, ctx := shop(t, url, keyring.Generate()), t.Context()
	// It names a host of the workspace, which it does not serve.
	chain, _ := testcert.New(t, until, "a.test")
	if _, err := s.PutCertificate(ctx, "shop", "partner", store.NewCertificate{Purpose: store.PurposeClient, Chain: chain, Key: []byte("secret")}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ServedCertificates(ctx)
	if err != nil || len(list.Certificates) != 0 || len(list.Clients) != 1 {
		t.Fatalf("%+v, %v", list, err)
	}
	if c := list.Clients[0]; c.Workspace != "shop" || c.Name != "partner" || c.Chain != chain || string(c.Key) != "secret" {
		t.Errorf("%+v", c)
	}
	hosts, err := s.HostCertificates(ctx)
	if err != nil || len(hosts) != 1 || hosts[0].Client != "partner" || hosts[0].Host != "" || !hosts[0].NotAfter.Equal(until) {
		t.Errorf("%+v, %v", hosts, err)
	}
	execute(t, url, "ALTER TABLE entities RENAME TO other")
	if err := s.DeleteCertificate(ctx, "shop", "partner"); err == nil {
		t.Error("the certificate is deleted without a look at the services")
	}
}

// The gateways learn at once that a workspace checks its clients, and that it stops.
func TestClientAuthoritiesArePublished(t *testing.T) {
	s, ctx := shop(t, testdb.New(t), keyring.Generate()), t.Context()
	root, revocations := testcert.NewAuthority(t, "Root", nil).PEM, "CRL"
	for _, authorities := range []*string{&root, nil} {
		lists := &revocations
		if authorities == nil {
			lists = nil
		}
		if _, err := s.UpdateWorkspace(ctx, "shop", func(w *store.Settings) { w.ClientAuthorities, w.ClientRevocations = authorities, lists }); err != nil {
			t.Fatal(err)
		}
		snapshot, err := s.LatestSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(snapshot.Body), `"client_authorities":{"shop":`); got != (authorities != nil) {
			t.Errorf("got %s", snapshot.Body)
		}
		if got := strings.Contains(string(snapshot.Body), `"client_revocations":{"shop":"CRL"}`); got != (lists != nil) {
			t.Errorf("got %s", snapshot.Body)
		}
	}
}
