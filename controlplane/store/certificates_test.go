package store_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/testcert"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func keys(t *testing.T, content []byte) *keyring.Keyring {
	t.Helper()
	ring, err := keyring.Parse(content)
	if err != nil {
		t.Fatal(err)
	}
	return ring
}

// shop opens a store with keys, and with a workspace that serves two hosts.
func shop(t *testing.T, url string, content []byte) *store.Store {
	t.Helper()
	s := open(t, url)
	if err := s.UseKeys(t.Context(), keys(t, content)); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreateWorkspace(t.Context(), "shop", store.Settings{Hosts: []string{"a.test", "b.test"}})
	if err != nil && !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	return s
}

func put(t *testing.T, s *store.Store, name string, until time.Time, hosts ...string) store.Certificate {
	t.Helper()
	chain, _ := testcert.New(t, until, hosts...)
	saved, err := s.PutCertificate(t.Context(), "shop", name, store.NewCertificate{Purpose: store.PurposeServer, Chain: chain, Key: []byte("key of " + name)})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func served(t *testing.T, s *store.Store) string {
	t.Helper()
	list, err := s.ServedCertificates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, c := range list.Certificates {
		parts = append(parts, string(c.Key)+": "+strings.Join(c.Hosts, " "))
	}
	return strings.Join(parts, ", ")
}

func TestCertificates(t *testing.T) {
	url, now := testdb.New(t), time.Now()
	s, ctx := shop(t, url, keyring.Generate()), t.Context()
	woken := make(chan struct{}, 100)
	go func() { _ = s.Listen(ctx, func() { woken <- struct{}{} }) }()
	expectWake := func(what string) {
		t.Helper()
		select {
		case <-woken:
		case <-time.After(5 * time.Second):
			t.Errorf("%s wakes nobody", what)
		}
	}
	expectWake("listening")

	if saved := put(t, s, "first", now.Add(time.Hour), "a.test", "other.test"); !slices.Equal(saved.Hosts, []string{"a.test"}) || !saved.Readable || saved.UpdatedAt.IsZero() {
		t.Errorf("%+v", saved)
	}
	expectWake("a certificate")
	put(t, s, "long", now.Add(48*time.Hour), "a.test", "b.test")
	put(t, s, "useless", now.Add(time.Hour), "other.test")
	if got := served(t, s); got != "key of long: a.test b.test, key of first: a.test" {
		t.Errorf("got %s", got)
	}
	execute(t, url, `DO $$ BEGIN ASSERT (SELECT count(*) = 0 FROM certificates WHERE position('key of' in encode(private_key, 'escape')) > 0); END $$`)
	put(t, s, "long", now.Add(time.Minute), "b.test")

	entries, err := s.Audit(ctx, store.AuditFilter{Kind: "certificate", Limit: 10})
	if err != nil || len(entries) != 4 || entries[0].Action != config.ActionUpdate || entries[1].Action != config.ActionCreate || strings.Contains(string(entries[0].After), "PRIVATE") {
		t.Errorf("%+v, %v", entries, err)
	}

	// The hosts of the workspace decide, even without any route.
	for len(woken) > 0 {
		<-woken
	}
	if _, err := s.UpdateWorkspace(ctx, "shop", func(w *store.Settings) { w.Hosts = []string{"b.test"} }); err != nil {
		t.Fatal(err)
	}
	expectWake("a change of the hosts")
	if got := served(t, s); got != "key of long: b.test" {
		t.Errorf("got %s", got)
	}

	if err := s.DeleteCertificate(ctx, "shop", "first"); err != nil {
		t.Error(err)
	}
	if err := s.DeleteCertificate(ctx, "shop", "first"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if list, err := s.Certificates(ctx, "shop"); err != nil || len(list) != 2 || list[0].Name != "long" {
		t.Errorf("%+v, %v", list, err)
	}
	if err := s.DeleteWorkspace(ctx, "shop"); err != nil {
		t.Error(err)
	}
	if got := served(t, s); got != "" {
		t.Errorf("got %s", got)
	}
	if _, err := s.PutCertificate(ctx, "shop", "x", store.NewCertificate{Purpose: store.PurposeServer}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestEncryptionKeys(t *testing.T) {
	url, before, after := testdb.New(t), keyring.Generate(), keyring.Generate()
	s, ctx := shop(t, url, before), t.Context()
	put(t, s, "a", time.Now().Add(time.Hour), "a.test")

	// The new key first, then alone.
	shop(t, url, slices.Concat(after, before))
	s = shop(t, url, after)
	if got := served(t, s); got != "key of a: a.test" {
		t.Errorf("got %s", got)
	}

	// Lost, or never given.
	for _, content := range [][]byte{before, nil} {
		lost := open(t, url)
		if content != nil {
			lost = shop(t, url, content)
		} else if err := lost.UseKeys(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if lost.KeepsCertificates() != (content != nil) {
			t.Error("the store does not say whether it has keys")
		}
		if _, err := lost.ServedCertificates(ctx); err == nil || !strings.Contains(err.Error(), "certificate a of the workspace shop") {
			t.Errorf("got %v", err)
		}
		if list, err := lost.Certificates(ctx, "shop"); err != nil || len(list) != 1 || list[0].Readable {
			t.Errorf("%+v, %v", list, err)
		}
	}
	if _, err := open(t, url).PutCertificate(ctx, "shop", "b", store.NewCertificate{Purpose: store.PurposeServer}); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}

	// Moved to another row: worth nothing.
	put(t, s, "b", time.Now().Add(time.Hour), "b.test")
	execute(t, url, "UPDATE certificates SET private_key = (SELECT private_key FROM certificates WHERE name = 'a')")
	if _, err := s.ServedCertificates(ctx); err == nil {
		t.Error("a private key can be moved")
	}
}

func TestBrokenCertificates(t *testing.T) {
	url, content := testdb.New(t), keyring.Generate()
	s, ctx := shop(t, url, content), t.Context()
	put(t, s, "a", time.Now().Add(time.Hour), "a.test")
	if _, err := s.PutCertificate(ctx, "shop", "b", store.NewCertificate{Purpose: store.PurposeServer, Chain: "not a certificate"}); err == nil {
		t.Error("the change is saved")
	}
	expectFailures := func() {
		t.Helper()
		_, err := s.Certificates(ctx, "shop")
		_, servedErr := s.ServedCertificates(ctx)
		_, putErr := s.PutCertificate(ctx, "shop", "a", store.NewCertificate{Purpose: store.PurposeServer})
		if err == nil || servedErr == nil || putErr == nil {
			t.Errorf("%v, %v, %v", err, servedErr, putErr)
		}
	}
	execute(t, url, "UPDATE certificates SET chain = 'x'")
	expectFailures()
	execute(t, url, "CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RAISE EXCEPTION ''no''; END'; CREATE TRIGGER refuse BEFORE UPDATE ON certificates FOR EACH ROW EXECUTE FUNCTION refuse()")
	if err := s.UseKeys(ctx, keys(t, slices.Concat(keyring.Generate(), content))); err == nil {
		t.Error("a key that is not replaced is not reported")
	}
	execute(t, url, "ALTER TABLE certificates RENAME TO other")
	expectFailures()
	if err := s.UseKeys(ctx, keys(t, content)); err == nil {
		t.Error("no error")
	}
}
