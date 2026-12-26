//go:build integration

package integration

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// openIDProvider is a false provider, which signs everybody in as ann.
type openIDProvider struct {
	t       *testing.T
	key     *rsa.PrivateKey
	address string
	secret  string
	// What the last browser asked for.
	challenge, nonce string
}

func (p *openIDProvider) token(claims map[string]any) string {
	p.t.Helper()
	encode := base64.RawURLEncoding.EncodeToString
	claims["iss"], claims["sub"], claims["exp"] = p.address, "ann", time.Now().Add(time.Hour).Unix()
	payload, err := json.Marshal(claims)
	if err != nil {
		p.t.Error(err)
	}
	signed := encode([]byte(`{"alg":"RS256","kid":"k1"}`)) + "." + encode(payload)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(nil, p.key, crypto.SHA256, digest[:])
	if err != nil {
		p.t.Error(err)
	}
	return signed + "." + encode(signature)
}

func (p *openIDProvider) answer(r *http.Request) any {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		return map[string]any{
			"issuer": p.address, "jwks_uri": p.address + "/keys", "authorization_endpoint": p.address + "/authorize",
			"token_endpoint": p.address + "/token", "introspection_endpoint": p.address + "/introspect",
			"end_session_endpoint": p.address + "/logout",
		}
	case "/keys":
		modulus := base64.RawURLEncoding.EncodeToString(p.key.N.Bytes())
		return map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k1", "use": "sig", "n": modulus, "e": "AQAB"}}}
	}
	if id, secret, _ := r.BasicAuth(); id != "web" || secret != p.secret {
		return map[string]any{"error": "invalid_client"}
	}
	if r.URL.Path == "/introspect" {
		return map[string]any{"active": r.PostFormValue("token") == "opaque", "sub": "ann", "aud": "api"}
	}
	verifier := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if r.PostFormValue("code") != "c0de" || base64.RawURLEncoding.EncodeToString(verifier[:]) != p.challenge {
		return map[string]any{"error": "invalid_grant"}
	}
	return map[string]any{"id_token": p.token(map[string]any{"aud": "web", "nonce": p.nonce, "email": "ann@example.com"})}
}

func newOpenIDProvider(t *testing.T, secret string) *openIDProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	provider := &openIDProvider{t: t, key: key, secret: secret}
	provider.address = serve(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(provider.answer(r))
	})
	return provider
}

// browse asks for a page without following the redirections.
func browse(t *testing.T, host, path string, cookies map[string]string) (int, *url.URL, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, gateway+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	request.Header.Set("Accept", "text/html")
	request.Header.Set("X-Email", "forged@example.com")
	for name, value := range cookies {
		request.AddCookie(&http.Cookie{Name: name, Value: value}) // #nosec G124 -- sent by the browser
	}
	browser := *client
	browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := browser.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	for _, cookie := range response.Cookies() {
		cookies[cookie.Name] = cookie.Value
	}
	var body strings.Builder
	if err := response.Write(&body); err != nil {
		t.Fatal(err)
	}
	_, content, _ := strings.Cut(body.String(), "\r\n\r\n")
	location, _ := response.Location()
	return response.StatusCode, location, content
}

func TestOpenIDConnect(t *testing.T) {
	provider := newOpenIDProvider(t, secret(t, "testopenidconnect", "sso"))
	host := workspace(t, strings.ReplaceAll(`
services: [{name: echo, host: echo, port: 8080}]
routes:
  - {name: api, service: echo, hosts: [HOST], paths: [/api]}
  - {name: app, service: echo, hosts: [HOST], paths: [/app]}
consumers: [{name: ann, custom_id: ann}]
plugins:
  - name: api
    plugin: oidc
    route: api
    config: {issuer: ISSUER, audiences: [api], introspection: true, client_id: web, secret: sso}
  - name: app
    plugin: oidc
    route: app
    config:
      issuer: ISSUER
      client_id: web
      secret: sso
      redirect_uri: "https://app.test/app/callback"
      logout_path: /app/logout
      claim_headers: {X-Email: email}
`, "ISSUER", provider.address))
	awaitSecret(t, host, "/api")

	t.Run("tokens", func(t *testing.T) {
		for token, want := range map[string]int{
			"": 401, "opaque": 200, "unknown": 401,
			provider.token(map[string]any{"aud": "api"}): 200, provider.token(map[string]any{"aud": "web"}): 401,
		} {
			response, body := send(t, host, "GET", "/api", "", map[string]string{"Authorization": "Bearer " + token})
			if response.StatusCode != want || (want == 200 && decode(t, body).Headers["x-consumer-name"] != "ann") {
				t.Errorf("%.20s: got %d, want %d: %s", token, response.StatusCode, want, body)
			}
		}
	})

	t.Run("sign-in", func(t *testing.T) {
		cookies := map[string]string{}
		status, location, body := browse(t, host, "/app/orders?page=2", cookies)
		if status != http.StatusFound || !strings.HasPrefix(location.String(), provider.address+"/authorize?") {
			t.Fatalf("got %d to %v: %s", status, location, body)
		}
		asked := location.Query()
		provider.challenge, provider.nonce = asked.Get("code_challenge"), asked.Get("nonce")
		back := "/app/callback?" + url.Values{"code": {"c0de"}, "state": {asked.Get("state")}}.Encode()
		if status, _, body := browse(t, host, back, map[string]string{}); status != http.StatusBadRequest {
			t.Errorf("another browser got %d: %s", status, body)
		}
		status, location, body = browse(t, host, back, cookies)
		if status != http.StatusFound || location.String() != "https://app.test/app/orders?page=2" {
			t.Fatalf("got %d to %v: %s", status, location, body)
		}
		status, _, body = browse(t, host, "/app/orders", cookies)
		if status != http.StatusOK {
			t.Fatalf("got %d: %s", status, body)
		}
		received := decode(t, body).Headers
		if received["x-email"] != "ann@example.com" || received["x-consumer-name"] != "ann" || received["cookie"] != "" {
			t.Errorf("the service received %v", received)
		}
		if status, location, _ := browse(t, host, "/app/logout", cookies); status != http.StatusFound || location.Path != "/logout" {
			t.Errorf("got %d to %v", status, location)
		}
		if status, _, _ := browse(t, host, "/app/orders", cookies); status != http.StatusFound {
			t.Errorf("the session is still open: got %d", status)
		}
	})
}

// awaitSecret waits until the gateway has read its secrets again, which it does every 10
// seconds.
func awaitSecret(t *testing.T, host, path string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if response, _ := send(t, host, "GET", path, "", nil); response.StatusCode != http.StatusServiceUnavailable {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("the gateway did not read its secret")
}
