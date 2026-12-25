package store_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/testcert"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

const directory = "https://authority.test/directory"

// automatic turns the switch of the workspace shop on, with these hosts.
func automatic(t *testing.T, s *store.Store, hosts ...string) {
	t.Helper()
	if _, err := s.UpdateWorkspace(t.Context(), "shop", func(w *store.Settings) {
		w.Hosts, w.AutomaticCertificates = hosts, len(hosts) > 0
	}); err != nil {
		t.Fatal(err)
	}
}

func plan(t *testing.T, s *store.Store, directory string, want int) {
	t.Helper()
	if planned, err := s.PlanCertificates(t.Context(), directory); err != nil || planned != want {
		t.Errorf("%d planned, want %d, %v", planned, want, err)
	}
}

// take returns the hosts that are due, in alphabetical order.
func take(t *testing.T, s *store.Store) []store.DueCertificate {
	t.Helper()
	var all []store.DueCertificate
	for {
		due, err := s.TakeCertificate(t.Context())
		if errors.Is(err, store.ErrNotFound) {
			slices.SortFunc(all, func(a, b store.DueCertificate) int { return strings.Compare(a.Host, b.Host) })
			return all
		}
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, due)
	}
}

func hostsOf(due []store.DueCertificate) string {
	var hosts []string
	for _, d := range due {
		hosts = append(hosts, d.Host)
	}
	return strings.Join(hosts, " ")
}

// save gives a certificate to a.test, as an authority does.
func save(t *testing.T, s *store.Store, until time.Time) string {
	t.Helper()
	chain, _ := testcert.New(t, until, "a.test")
	signed := store.SignedCertificate{Host: "a.test", Directory: directory, Chain: chain, Key: []byte("key of a.test"), NextAt: until}
	if err := s.SaveCertificate(t.Context(), signed); err != nil {
		t.Fatal(err)
	}
	return chain
}

func account(t *testing.T, s *store.Store, key string) string {
	t.Helper()
	kept, err := s.AuthorityKey(t.Context(), directory, func() ([]byte, string) { return []byte(key), "print of " + key })
	if err != nil {
		t.Fatal(err)
	}
	return string(kept)
}

func TestPlanCertificates(t *testing.T) {
	url, now := testdb.New(t), time.Now()
	s := shop(t, url, keyring.Generate())
	plan(t, s, directory, 0)
	put(t, s, "given", now.Add(time.Hour), "a.test")
	put(t, s, "expired", now.Add(-time.Hour), "b.test")
	automatic(t, s, "a.test", "b.test", "c.test", "*.d.test")
	plan(t, s, directory, 2)
	if got := hostsOf(take(t, s)); got != "b.test c.test" {
		t.Errorf("got %s", got)
	}

	// Nothing changes for the ones that were already there.
	plan(t, s, directory, 2)
	if got := take(t, s); len(got) != 0 {
		t.Errorf("two instances have the same hosts: %v", got)
	}
	plan(t, s, "https://other.test/", 2)
	if got := hostsOf(take(t, s)); got != "b.test c.test" {
		t.Errorf("another authority is not asked: %s", got)
	}
	automatic(t, s)
	plan(t, s, directory, 0)
	if list, err := s.AutomaticCertificates(t.Context(), "shop"); err != nil || len(list) != 0 {
		t.Errorf("%v, %v", list, err)
	}
}

func TestAutomaticCertificates(t *testing.T) {
	url, now := testdb.New(t), time.Now().Truncate(time.Second)
	s, ctx := shop(t, url, keyring.Generate()), t.Context()
	automatic(t, s, "a.test", "b.test")
	plan(t, s, directory, 2)
	if account(t, s, "one") != "one" || account(t, s, "two") != "one" {
		t.Error("the account changes")
	}
	found, err := s.ServedCertificates(ctx)
	if err != nil || len(found.Certificates) != 0 || !slices.Equal(found.Challenges, []store.ServedChallenge{
		{Workspace: "shop", Host: "a.test", Thumbprint: "print of one"}, {Workspace: "shop", Host: "b.test", Thumbprint: "print of one"},
	}) {
		t.Errorf("%+v, %v", found, err)
	}

	take(t, s)
	chain := save(t, s, now.Add(-time.Minute))
	for range 2 {
		if err := s.PostponeCertificate(ctx, "b.test", "refused", now.Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if got := served(t, s); got != "key of a.test: a.test" {
		t.Errorf("got %s", got)
	}
	list, err := s.AutomaticCertificates(ctx, "shop")
	if err != nil || len(list) != 2 || list[0].Certificate == nil || list[0].Problem != "" || list[1].Certificate != nil || list[1].Problem != "refused" || !list[1].NextAt.Equal(now.Add(-time.Second)) {
		t.Errorf("%+v, %v", list, err)
	}
	if got := take(t, s); !slices.Equal(got, []store.DueCertificate{{Host: "a.test", Chain: chain}, {Host: "b.test", Failures: 2}}) {
		t.Errorf("got %+v", got)
	}

	// Another authority signs a new one, and the gateways keep the old one meanwhile.
	plan(t, s, "https://other.test/", 2)
	if got := take(t, s); len(got) != 2 || got[0].Chain != "" {
		t.Errorf("got %+v", got)
	}
	if got := served(t, s); got != "key of a.test: a.test" {
		t.Errorf("got %s", got)
	}
}

func TestHostCertificates(t *testing.T) {
	url, now := testdb.New(t), time.Now().Truncate(time.Second).UTC()
	s := shop(t, url, keyring.Generate())
	automatic(t, s, "a.test", "b.test", "c.test")
	plan(t, s, directory, 3)
	save(t, s, now.Add(time.Hour))
	if err := s.PostponeCertificate(t.Context(), "b.test", "refused", now); err != nil {
		t.Fatal(err)
	}
	put(t, s, "short", now.Add(time.Minute), "a.test")
	put(t, s, "long", now.Add(48*time.Hour), "c.test")
	list, err := s.HostCertificates(t.Context())
	for i := range list {
		list[i].NotAfter = list[i].NotAfter.UTC()
	}
	if want := []store.HostCertificate{
		{Workspace: "shop", Host: "a.test", NotAfter: now.Add(time.Hour), Automatic: true},
		{Workspace: "shop", Host: "b.test", Automatic: true, Failing: true},
		{Workspace: "shop", Host: "c.test", NotAfter: now.Add(48 * time.Hour)},
	}; err != nil || !slices.Equal(list, want) {
		t.Errorf("%+v, %v", list, err)
	}
}

// What the control plane obtained itself is obtained again when its key is lost.
func TestLostKeysOfAutomaticCertificates(t *testing.T) {
	url, before, after := testdb.New(t), keyring.Generate(), keyring.Generate()
	s := shop(t, url, before)
	automatic(t, s, "a.test")
	plan(t, s, directory, 1)
	account(t, s, "one")
	take(t, s)
	save(t, s, time.Now().Add(time.Hour))

	shop(t, url, slices.Concat(after, before))
	s = shop(t, url, after)
	if got := served(t, s); got != "key of a.test: a.test" || account(t, s, "two") != "one" {
		t.Errorf("the new key does not replace the other: %s", got)
	}

	if _, err := open(t, url).ServedCertificates(t.Context()); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}
	s = shop(t, url, before)
	if got := served(t, s); got != "" || hostsOf(take(t, s)) != "a.test" || account(t, s, "two") != "two" {
		t.Errorf("got %s", got)
	}
}

func TestAutomaticCertificatesFailures(t *testing.T) {
	url := testdb.New(t)
	s, ctx := shop(t, url, keyring.Generate()), t.Context()
	automatic(t, s, "a.test")
	plan(t, s, directory, 1)
	save(t, s, time.Now().Add(time.Hour))
	create := func() ([]byte, string) { return nil, "" }

	without := open(t, url)
	_, err := without.AuthorityKey(ctx, directory, create)
	if saveErr := without.SaveCertificate(ctx, store.SignedCertificate{Host: "a.test"}); !errors.Is(err, store.ErrNoEncryptionKey) || !errors.Is(saveErr, store.ErrNoEncryptionKey) {
		t.Errorf("%v, %v", err, saveErr)
	}

	expectReadFailures := func(name string) {
		t.Helper()
		_, listErr := s.AutomaticCertificates(ctx, "shop")
		_, servedErr := s.ServedCertificates(ctx)
		_, hostsErr := s.HostCertificates(ctx)
		if listErr == nil || servedErr == nil || hostsErr == nil {
			t.Errorf("%s: %v, %v, %v", name, listErr, servedErr, hostsErr)
		}
	}
	execute(t, url, "UPDATE automatic_certificates SET private_key = 'x'")
	if _, err := s.ServedCertificates(ctx); err == nil || !strings.Contains(err.Error(), "automatic certificate of a.test") {
		t.Errorf("got %v", err)
	}
	execute(t, url, "UPDATE automatic_certificates SET chain = 'x'")
	expectReadFailures("a damaged certificate")

	execute(t, url, "INSERT INTO certificates (workspace, name, chain, private_key) VALUES ('shop', 'x', 'x', 'x')")
	if _, err := s.HostCertificates(ctx); err == nil {
		t.Error("a damaged certificate of an administrator is hidden")
	}
	if _, err := s.PlanCertificates(ctx, directory); err == nil {
		t.Error("a damaged certificate of an administrator is replaced")
	}
	execute(t, url, "DELETE FROM certificates")

	execute(t, url, "ALTER TABLE automatic_certificates RENAME TO other; ALTER TABLE acme_accounts RENAME TO others")
	expectReadFailures("no table")
	_, planErr := s.PlanCertificates(ctx, directory)
	_, takeErr := s.TakeCertificate(ctx)
	_, keyErr := s.AuthorityKey(ctx, directory, create)
	saveErr := s.SaveCertificate(ctx, store.SignedCertificate{Host: "a.test"})
	if planErr == nil || takeErr == nil || errors.Is(takeErr, store.ErrNotFound) || keyErr == nil || saveErr == nil || s.PostponeCertificate(ctx, "a.test", "", time.Now()) == nil {
		t.Errorf("%v, %v, %v, %v", planErr, takeErr, keyErr, saveErr)
	}
	execute(t, url, "ALTER TABLE certificates RENAME TO givens")
	if _, err := s.PlanCertificates(ctx, directory); err == nil {
		t.Error("no error")
	}
	if _, err := s.HostCertificates(ctx); err == nil {
		t.Error("no error")
	}
}
