package issuer_test

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/issuer"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

// fakeStore holds one host.
type fakeStore struct {
	due []store.DueCertificate
	// plans counts the passes. planError, takeError and saveError make it fail.
	plans                                     int
	planError, takeError, saveError, keyError error

	key        []byte
	thumbprint string

	chain, private string
	problem        string
	nextAt         time.Time
}

func (f *fakeStore) PlanCertificates(context.Context, string) (int, error) {
	f.plans++
	return len(f.due), f.planError
}

func (f *fakeStore) AuthorityKey(_ context.Context, _ string, create func() ([]byte, string)) ([]byte, error) {
	if f.key == nil {
		f.key, f.thumbprint = create()
	}
	return f.key, f.keyError
}

func (f *fakeStore) TakeCertificate(context.Context) (store.DueCertificate, error) {
	if f.takeError != nil {
		return store.DueCertificate{}, f.takeError
	}
	if len(f.due) == 0 {
		return store.DueCertificate{}, store.ErrNotFound
	}
	first := f.due[0]
	f.due = f.due[1:]
	return first, nil
}

func (f *fakeStore) SaveCertificate(_ context.Context, signed store.SignedCertificate) error {
	f.chain, f.private, f.nextAt = signed.Chain, string(signed.Key), signed.NextAt
	return f.saveError
}

func (f *fakeStore) PostponeCertificate(_ context.Context, _, problem string, nextAt time.Time) error {
	f.problem, f.nextAt = problem, nextAt
	return f.saveError
}

func start(t *testing.T, due ...store.DueCertificate) (*authority, *fakeStore, *issuer.Issuer) {
	t.Helper()
	a, s := newAuthority(t), &fakeStore{due: due}
	i := issuer.New(s, a.URL+"/directory", "test", slog.New(slog.DiscardHandler))
	a.answer = func(token string) string { return token + "." + s.thumbprint }
	i.HTTPClient, i.CheckPause = a.client(), 30*time.Millisecond
	return a, s, i
}

func pass(t *testing.T, i *issuer.Issuer) {
	t.Helper()
	if err := i.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// between tells whether the store must look again after so long.
func (f *fakeStore) between(t *testing.T, least, most time.Duration) {
	t.Helper()
	if in := time.Until(f.nextAt); in < least-time.Minute || in > most+time.Minute {
		t.Errorf("next look in %v, want %v to %v", in, least, most)
	}
}

func TestObtain(t *testing.T) {
	a, s, i := start(t, store.DueCertificate{Host: "shop.test"}, store.DueCertificate{Host: "far.test"})
	begun := time.Now()
	pass(t, i)
	pair, err := tls.X509KeyPair([]byte(s.chain), []byte(s.private))
	if err != nil || pair.Leaf.DNSNames[0] != "far.test" || s.problem != "" {
		t.Errorf("%v, problem %q", err, s.problem)
	}
	s.between(t, 6*time.Hour, 7*time.Hour)
	if waited := time.Since(begun); waited < 5*i.CheckPause {
		t.Errorf("the gateways that nobody can see have %v to be ready", waited)
	}
	if a.accounts != 1 || a.orders != 2 || a.replaced != "" {
		t.Errorf("%d accounts, %d orders, replaces %q", a.accounts, a.orders, a.replaced)
	}
}

func TestGatewayThatIsNotReady(t *testing.T) {
	a, s, i := start(t, store.DueCertificate{Host: "shop.test"})
	proof, calls := a.answer, 0
	a.answer = func(token string) string {
		if calls++; calls < 3 {
			return "not found"
		}
		return proof(token)
	}
	if pass(t, i); s.chain == "" {
		t.Error("the control plane does not wait for the gateway")
	}
}

func TestNothingIsAskedForNothing(t *testing.T) {
	for host, want := range map[string]string{
		"shop.test": "shop.test does not lead to a gateway", "unknown.test": "The DNS does not know unknown.test.", "a b": "not the name of a site",
	} {
		a, s, i := start(t, store.DueCertificate{Host: host, Failures: 10})
		a.answer = func(string) string { return "another site" }
		pass(t, i)
		if a.accounts+a.orders != 0 || !strings.Contains(s.problem, want) {
			t.Errorf("%s: %d accounts, %d orders, %q", host, a.accounts, a.orders, s.problem)
		}
		s.between(t, 5*time.Minute, 5*time.Minute)
	}
}

// A proxy would answer in place of the host.
func TestBehindProxy(t *testing.T) {
	a, s, i := start(t, store.DueCertificate{Host: "shop.test"})
	a.answer = func(string) string { return "another site" }
	i.Proxy = func(*http.Request) (*url.URL, error) { return url.Parse("http://proxy.test") }
	if pass(t, i); s.chain == "" {
		t.Errorf("nothing is asked: %s", s.problem)
	}
}

func TestRefusal(t *testing.T) {
	for failures, least := range map[int]time.Duration{0: time.Hour, 2: 4 * time.Hour, 50: 24 * time.Hour} {
		a, s, i := start(t, store.DueCertificate{Host: "shop.test", Failures: failures})
		a.refusal = "forbidden by policy" + strings.Repeat("é", 600)
		pass(t, i)
		if !strings.HasPrefix(s.problem, "The authority refused: forbidden by policy") || len([]rune(s.problem)) != 501 {
			t.Errorf("got %q", s.problem)
		}
		s.between(t, least, least+least/10)
	}
	a, s, i := start(t, store.DueCertificate{Host: "shop.test"})
	a.Close()
	if pass(t, i); s.problem == "" || s.chain != "" {
		t.Errorf("without authority: %q", s.problem)
	}
}

func TestRenewal(t *testing.T) {
	const day = 24 * time.Hour
	for name, test := range map[string]struct {
		life    time.Duration
		advice  time.Duration // from now, 0 without advice
		renewed bool
		next    time.Duration
	}{
		"young":              {90 * day, 0, false, 6 * time.Hour},
		"old":                {80 * time.Minute, 0, true, 6 * time.Hour},
		"soon old":           {3 * time.Hour, 0, false, time.Hour},
		"young, but revoked": {90 * day, -time.Hour, true, 6 * time.Hour},
		"old, but wanted":    {80 * time.Minute, 2 * time.Hour, false, 2 * time.Hour},
	} {
		a, s, i := start(t)
		s.due = []store.DueCertificate{{Host: "shop.test", Chain: string(a.sign([]string{"shop.test"}, a.key.Public(), test.life))}}
		if test.advice != 0 {
			a.window = time.Now().Add(test.advice)
		}
		pass(t, i)
		if renewed := s.chain != ""; renewed != test.renewed || s.problem != "" {
			t.Errorf("%s: renewed %v, problem %q", name, renewed, s.problem)
		}
		if replaces := a.replaced != ""; replaces != test.renewed {
			t.Errorf("%s: replaces %q", name, a.replaced)
		}
		s.between(t, test.next, test.next+test.next/10)
	}
}

func TestStoreFailures(t *testing.T) {
	broken := errors.New("broken")
	for name, change := range map[string]func(*fakeStore){
		"plan": func(s *fakeStore) { s.planError = broken },
		"key":  func(s *fakeStore) { s.keyError = broken },
		"take": func(s *fakeStore) { s.takeError = broken },
		"save": func(s *fakeStore) { s.saveError = broken },
	} {
		_, s, i := start(t, store.DueCertificate{Host: "shop.test"})
		if change(s); !errors.Is(i.Pass(t.Context()), broken) {
			t.Errorf("%s: no error", name)
		}
	}
	for _, key := range []string{"text", "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"} {
		_, s, i := start(t, store.DueCertificate{Host: "shop.test"})
		if s.key = []byte(key); i.Pass(t.Context()) == nil {
			t.Errorf("the key %q is accepted", key)
		}
	}
}

func TestStop(t *testing.T) {
	a, s, i := start(t, store.DueCertificate{Host: "shop.test"})
	ctx, cancel := context.WithCancel(t.Context())
	a.answer = func(string) string { cancel(); return "" }
	i.CheckPause = time.Hour
	if err := i.Pass(ctx); !errors.Is(err, context.Canceled) || s.problem != "" {
		t.Errorf("%v, %q", err, s.problem)
	}
}

func TestRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &fakeStore{planError: errors.New("broken")}
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		issuer.New(s, "", "", slog.New(slog.DiscardHandler)).Run(ctx)
		if s.plans != 3 {
			t.Errorf("%d passes", s.plans)
		}
	})
}
