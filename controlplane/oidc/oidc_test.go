package oidc_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"

	"github.com/soaig-org/soaig-core/controlplane/oidc"
)

// provider is a small OpenID Connect provider.
type provider struct {
	*httptest.Server
	t   *testing.T
	key *rsa.PrivateKey
	// claims replace the ones of a correct identity token.
	claims map[string]any
	// asked is the address where the person was sent.
	asked url.Values
	down  bool
	// scopes are the ones that the provider says it knows.
	scopes []string
}

func newProvider(t *testing.T) *provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &provider{t: t, key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		if p.down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		p.reply(w, map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token", "jwks_uri": p.URL + "/keys",
			"scopes_supported": p.scopes, "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		p.reply(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", p.token)
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func (p *provider) reply(w http.ResponseWriter, document any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(document); err != nil {
		p.t.Error(err)
	}
}

// token checks the code and its verifier, as a real provider does.
func (p *provider) token(w http.ResponseWriter, r *http.Request) {
	id, secret, _ := r.BasicAuth()
	if id != "soaig" || secret != "secret" || r.FormValue("code") != "valid" ||
		oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != p.asked.Get("code_challenge") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	claims := map[string]any{
		"iss": p.URL, "aud": "soaig", "sub": "42", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": p.asked.Get("nonce"),
	}
	maps.Copy(claims, p.claims)
	content, err := json.Marshal(claims)
	if err != nil {
		p.t.Error(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: p.key, KeyID: "1"}}, nil)
	if err != nil {
		p.t.Error(err)
		return
	}
	signed, err := signer.Sign(content)
	if err != nil {
		p.t.Error(err)
		return
	}
	raw, err := signed.CompactSerialize()
	if err != nil {
		p.t.Error(err)
	}
	p.reply(w, map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": raw})
}

func (p *provider) client(secret string) *oidc.Client {
	return oidc.New(oidc.Config{
		Issuer: p.URL, ClientID: "soaig", ClientSecret: "secret", RedirectURL: "https://soaig.test/callback", GroupsClaim: "groups", Secret: secret,
	})
}

func (p *provider) begin(c *oidc.Client) {
	p.t.Helper()
	address, err := c.Begin(p.t.Context(), "challenge", time.Now())
	if err != nil {
		p.t.Fatal(err)
	}
	parsed, err := url.Parse(address)
	if err != nil {
		p.t.Fatal(err)
	}
	p.asked = parsed.Query()
}

func (p *provider) answer() url.Values {
	return url.Values{"state": {p.asked.Get("state")}, "code": {"valid"}}
}

func TestAddressThatNobodyChecked(t *testing.T) {
	p := newProvider(t)
	for _, c := range []struct {
		verified any
		denied   bool
	}{{nil, false}, {true, false}, {"true", false}, {false, true}, {"false", true}} {
		p.claims = map[string]any{"email": "ada@example.com"}
		if c.verified != nil {
			p.claims["email_verified"] = c.verified
		}
		p.begin(p.client("shared"))
		if person, _, err := p.client("shared").Finish(t.Context(), p.answer(), time.Now()); err != nil || person.EmailDenied != c.denied {
			t.Errorf("%v: %+v, %v", c.verified, person, err)
		}
	}
}

func TestSignIn(t *testing.T) {
	p := newProvider(t)
	for _, c := range []struct {
		claims map[string]any
		name   string
		groups []string
	}{
		{map[string]any{"preferred_username": "ada", "email": "ada@example.com", "groups": []any{"a", 1, "b"}}, "ada", []string{"a", "b"}},
		{map[string]any{"email": "ada@example.com", "groups": "a"}, "ada@example.com", []string{"a"}},
		{nil, "42", nil},
	} {
		p.claims = c.claims
		p.begin(p.client("shared"))
		if p.asked.Get("redirect_uri") != "https://soaig.test/callback" || p.asked.Get("code_challenge_method") != "S256" {
			t.Errorf("%v", p.asked)
		}
		// Another instance of the control plane finishes.
		person, challenge, err := p.client("shared").Finish(t.Context(), p.answer(), time.Now())
		if err != nil || challenge != "challenge" || person.Subject != p.URL+" 42" || person.Name != c.name || !slices.Equal(person.Groups, c.groups) {
			t.Errorf("%+v, %q, %v", person, challenge, err)
		}
	}
}

func TestProfile(t *testing.T) {
	p := newProvider(t)
	c := p.client("shared")
	p.begin(c)
	p.claims = map[string]any{"given_name": "Ada", "family_name": "Love\x00lace", "email": strings.Repeat("a", 255)}
	person, _, err := c.Finish(t.Context(), p.answer(), time.Now())
	if err != nil || person.FirstName != "Ada" || person.LastName != "" || person.Email != "" || person.Name != "42" {
		t.Errorf("%+v, %v", person, err)
	}
}

func TestScopes(t *testing.T) {
	for want, supported := range map[string][]string{
		"openid profile email":        {"openid", "profile", "email"},
		"openid profile email groups": {"openid", "groups"},
	} {
		p := newProvider(t)
		p.scopes = supported
		p.begin(p.client("shared"))
		if got := p.asked.Get("scope"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestRefusedAnswers(t *testing.T) {
	p := newProvider(t)
	c := p.client("shared")
	p.begin(c)
	for name, claims := range map[string]map[string]any{
		"another sign in": {"nonce": "other"},
		"another client":  {"aud": "other"},
		"another issuer":  {"iss": "https://other.test"},
		"expired token":   {"exp": 1},
	} {
		p.claims = claims
		if _, _, err := c.Finish(t.Context(), p.answer(), time.Now()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	p.claims = nil
	wrongCode := p.answer()
	wrongCode.Set("code", "wrong")
	refusal := p.answer()
	refusal.Set("error", "access_denied")
	for name, answer := range map[string]url.Values{"wrong code": wrongCode, "refusal": refusal} {
		if _, _, err := c.Finish(t.Context(), answer, time.Now()); err == nil || errors.Is(err, oidc.ErrExpired) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p.key = other
	if _, _, err := c.Finish(t.Context(), p.answer(), time.Now()); err == nil {
		t.Error("a token that the provider did not sign is accepted")
	}
}

func TestStates(t *testing.T) {
	p := newProvider(t)
	c := p.client("shared")
	p.begin(c)
	if _, _, err := c.Finish(t.Context(), p.answer(), time.Now().Add(11*time.Minute)); !errors.Is(err, oidc.ErrExpired) {
		t.Errorf("late: %v", err)
	}
	if _, _, err := p.client("other").Finish(t.Context(), p.answer(), time.Now()); !errors.Is(err, oidc.ErrExpired) {
		t.Errorf("another secret: %v", err)
	}
	for _, state := range []string{"", "!", "YWJj"} {
		if _, _, err := c.Finish(t.Context(), url.Values{"state": {state}}, time.Now()); !errors.Is(err, oidc.ErrExpired) {
			t.Errorf("%q: %v", state, err)
		}
	}
}

func TestProviderDown(t *testing.T) {
	p := newProvider(t)
	c := p.client("shared")
	p.down = true
	if _, err := c.Begin(t.Context(), "challenge", time.Now()); err == nil {
		t.Error("no error")
	}
	p.down = false
	p.begin(c) // it works again without a restart
	p.down = true
	if _, _, err := p.client("shared").Finish(t.Context(), p.answer(), time.Now()); err == nil {
		t.Error("no error")
	}
}

// A provider that does not answer makes each person wait once, not in a queue.
func TestSignInsDoNotWaitForOneAnother(t *testing.T) {
	const people = 3
	var arrived sync.WaitGroup
	arrived.Add(people)
	mute := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived.Done()
		arrived.Wait()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(mute.Close)
	c := oidc.New(oidc.Config{Issuer: mute.URL})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var group sync.WaitGroup
	for range people {
		group.Go(func() {
			if _, err := c.Begin(ctx, "challenge", time.Now()); err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("got %v", err)
			}
		})
	}
	group.Wait()
}
