package adminapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/oidc"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

const verifier = "a random text that the portal keeps"

func challenge() string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// fakeProvider recognizes everyone as the same person.
type fakeProvider struct {
	person oidc.Person
	err    error
}

func (f *fakeProvider) Begin(_ context.Context, challenge string, _ time.Time) (string, error) {
	return "https://provider.test/?state=" + challenge, f.err
}

func (f *fakeProvider) Finish(_ context.Context, answer url.Values, _ time.Time) (oidc.Person, string, error) {
	return f.person, answer.Get("state"), f.err
}

func newSingleSignOn(t *testing.T) (client, *store.Store, *fakeProvider) {
	t.Helper()
	_, s := newClient(t)
	provider := &fakeProvider{person: oidc.Person{Subject: "issuer 1", Name: "ada@example.com", Groups: []string{"/team/admin"}}}
	h := handlerWith(t, s, func(o *adminapi.Options) {
		o.SingleSignOn = &adminapi.SingleSignOn{Provider: provider, Name: "Company", Portal: "https://soaig.test/portal/"}
	})
	return client{t: t, handler: h}, s, provider
}

// follow returns where the browser is sent.
func (c client) follow(path string) string {
	c.t.Helper()
	response := httptest.NewRecorder()
	c.handler.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
	if response.Code != http.StatusFound {
		c.t.Fatalf("%s: got %d, %s", path, response.Code, response.Body)
	}
	return response.Header().Get("Location")
}

func (c client) comeBack() (code string) {
	c.t.Helper()
	address := c.follow("/v1/session/oidc/callback?state=" + challenge())
	code, ok := strings.CutPrefix(address, "https://soaig.test/portal/#code=")
	if !ok {
		c.t.Fatalf("sent to %s", address)
	}
	return code
}

func TestSingleSignOn(t *testing.T) {
	c, _, _ := newSingleSignOn(t)
	if got := c.do("GET", "/v1/session/methods", "", http.StatusOK)["oidc"].(map[string]any)["name"]; got != "Company" {
		t.Errorf("got %v", got)
	}
	if got := c.follow("/v1/session/oidc?challenge=" + challenge()); got != "https://provider.test/?state="+challenge() {
		t.Errorf("sent to %s", got)
	}
	c.do("GET", "/v1/session/oidc?challenge=short", "", http.StatusBadRequest)

	const group = "/v1/groups/%2Fteam%2Fadmin"
	c.do("PUT", group, `{"administrator":false,"roles":{"default":"viewer"}}`, http.StatusOK)
	code := c.comeBack()
	c.do("POST", "/v1/session", `{"code":"`+code+`","verifier":"another"}`, http.StatusUnauthorized)
	credentials := `{"code":"` + code + `","verifier":"` + verifier + `"}`
	ada := c.as(c.do("POST", "/v1/session", credentials, http.StatusCreated)["token"].(string))
	c.do("POST", "/v1/session", credentials, http.StatusUnauthorized)

	me := ada.do("GET", "/v1/me", "", http.StatusOK)
	if me["name"] != "ada@example.com" || me["external"] != true || me["roles"].(map[string]any)["default"] != "viewer" {
		t.Errorf("%v", me)
	}
	ada.do("GET", "/v1/groups", "", http.StatusForbidden)
	ada.do("PUT", "/v1/me/password", `{"current":"","new":"a long new password"}`, http.StatusForbidden)
	ada.do("POST", "/v1/me/tokens", `{"name":"x","expires_at":"2100-01-01T00:00:00Z"}`, http.StatusForbidden)
	c.do("POST", "/v1/session", `{"name":"ada@example.com","password":""}`, http.StatusUnauthorized)
	if got := c.code(c.do("PUT", "/v1/users/ada@example.com", `{"administrator":true,"roles":{}}`, http.StatusConflict)); got != "external" {
		t.Errorf("got %s", got)
	}

	c.do("PUT", group, `{"administrator":true,"roles":{}}`, http.StatusOK)
	ada.do("GET", "/v1/me", "", http.StatusUnauthorized)
}

func TestRefusedSignIns(t *testing.T) {
	c, s, provider := newSingleSignOn(t)
	const callback = "/v1/session/oidc/callback"
	expect := func(path, want string) {
		t.Helper()
		if got := c.follow(path); got != "https://soaig.test/portal/#error="+want {
			t.Errorf("want %s, sent to %s", want, got)
		}
	}
	expect(callback, "no_role")
	c.do("PUT", "/v1/groups/%2Fteam%2Fadmin", `{"administrator":true,"roles":{}}`, http.StatusOK)
	provider.person.Name = "admin-token"
	expect(callback, "name_taken")
	if _, err := s.CreateUser(t.Context(), "bob", store.Profile{}, store.Rights{}, "hash"); err != nil {
		t.Fatal(err)
	}
	provider.person.Name = "bob"
	expect(callback, "name_taken")
	provider.err = oidc.ErrExpired
	expect(callback, "expired")
	provider.err = errors.New("access_denied")
	expect(callback, "provider_refused")
	expect("/v1/session/oidc?challenge="+challenge(), "provider_refused")

	s.Close()
	c.do("POST", "/v1/session", `{"code":"x","verifier":"y"}`, http.StatusInternalServerError)
}

func TestWithoutSingleSignOn(t *testing.T) {
	c, _ := newClient(t)
	if got := c.do("GET", "/v1/session/methods", "", http.StatusOK); got["oidc"] != nil || got["password"] != true {
		t.Errorf("%v", got)
	}
	c.do("GET", "/v1/session/oidc?challenge="+challenge(), "", http.StatusNotFound)
	c.do("GET", "/v1/session/oidc/callback", "", http.StatusNotFound)
}

func TestGroups(t *testing.T) {
	c, s := newClient(t)
	const path = "/v1/groups/%2Fteam%20one"
	saved := c.do("PUT", path, `{"name":"/team one","administrator":false,"roles":{"default":"editor"}}`, http.StatusOK)
	if saved["name"] != "/team one" || c.do("GET", path, "", http.StatusOK)["name"] != "/team one" {
		t.Errorf("%v", saved)
	}
	if got := names(c.do("GET", "/v1/groups", "", http.StatusOK)); len(got) != 1 {
		t.Errorf("%v", got)
	}
	if got := c.do("GET", "/v1/audit?kind=group", "", http.StatusOK)["items"].([]any); len(got) != 1 {
		t.Errorf("audit: %v", got)
	}
	for _, body := range []string{
		`{`, `{"roles":{}}`, `{"administrator":true}`, `{"name":"other","administrator":true,"roles":{}}`,
		`{"administrator":false,"roles":{"default":"owner"}}`,
	} {
		c.do("PUT", path, body, http.StatusUnprocessableEntity)
	}
	for _, name := range []string{strings.Repeat("a", 257), "a%00b", "a%FFb"} {
		c.do("PUT", "/v1/groups/"+name, `{"administrator":true,"roles":{}}`, http.StatusUnprocessableEntity)
	}
	c.do("DELETE", path, "", http.StatusNoContent)
	c.do("DELETE", path, "", http.StatusNotFound)
	c.do("GET", path, "", http.StatusNotFound)
	s.Close()
	c.do("GET", "/v1/groups", "", http.StatusInternalServerError)
	c.do("PUT", path, `{"administrator":true,"roles":{}}`, http.StatusInternalServerError)
}
