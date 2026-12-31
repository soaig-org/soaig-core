package adminapi_test

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/oidc"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

const (
	portalAddress = "https://soaig.example.com/portal/"
	signUpOpen    = `{"enabled":true,"email_domains":["Example.com","example.com"],"host_domain":"apis.example.com"}`
)

func withSignUp(o *adminapi.Options) { o.Emails, o.PortalAddress = true, portalAddress }

// link returns the code of the link in the next email.
func link(t *testing.T, s *store.Store) string {
	t.Helper()
	email, err := s.TakeEmail(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(regexp.QuoteMeta(portalAddress) + `#sign-up=(\S+)`).FindStringSubmatch(email.Body)
	if found == nil {
		t.Fatalf("no link in %q", email.Body)
	}
	return found[1]
}

func TestSignUp(t *testing.T) {
	admin, s := newClient(t)
	admin.handler = handlerWith(t, s, withSignUp)
	stranger := admin.as("nobody")
	const ask = `{"email":" Ann@Example.com "}`

	if got := stranger.do("GET", "/v1/session/methods", "", http.StatusOK); got["sign_up"] != nil {
		t.Errorf("the sign-up is open by default: %v", got)
	}
	stranger.do("POST", "/v1/sign-up/requests", ask, http.StatusNotFound)
	if got := admin.do("PUT", "/v1/sign-up", signUpOpen, http.StatusOK); len(got["email_domains"].([]any)) != 1 || got["available"] != true {
		t.Errorf("%v", got)
	}
	if got := admin.do("GET", "/v1/sign-up", "", http.StatusOK); got["enabled"] != true || got["plugins"] != nil {
		t.Errorf("%v", got)
	}
	if got := stranger.do("GET", "/v1/session/methods", "", http.StatusOK)["sign_up"].(map[string]any); got["host_domain"] != "apis.example.com" {
		t.Errorf("%v", got)
	}

	stranger.do("POST", "/v1/sign-up/requests", ask, http.StatusNoContent)
	code := link(t, s)
	accept := func(name, code string) string {
		return `{"code":"` + code + `","name":"` + name + `","password":"` + goodPassword + `","first_name":" Ann "}`
	}
	stranger.do("POST", "/v1/sign-up/accounts", accept("ann", "wrong"), http.StatusUnauthorized)
	if got := problem(stranger.do("POST", "/v1/sign-up/accounts", accept("default", code), http.StatusUnprocessableEntity)); got != "name" {
		t.Errorf("a taken name is a problem of %q", got)
	}
	session := stranger.do("POST", "/v1/sign-up/accounts", accept("ann", code), http.StatusCreated)
	stranger.do("POST", "/v1/sign-up/accounts", accept("bob", code), http.StatusUnauthorized)

	ann := admin.as(session["token"].(string))
	if me := ann.do("GET", "/v1/me", "", http.StatusOK); me["administrator"] != false || me["first_name"] != "Ann" || me["email"] != "ann@example.com" {
		t.Errorf("%v", me)
	}
	if got := names(ann.do("GET", "/v1/workspaces", "", http.StatusOK)); !slices.Equal(got, []string{"ann"}) {
		t.Errorf("she reads %v", got)
	}
	ann.do("POST", "/v1/workspaces/ann/services", `{"name":"orders","host":"orders.internal"}`, http.StatusCreated)
	ann.do("POST", "/v1/workspaces/ann/routes", `{"name":"orders","service":"orders","paths":["/orders"]}`, http.StatusCreated)
	ann.do("POST", "/v1/workspaces/ann/routes", `{"name":"stolen","service":"orders","hosts":["www.example.com"]}`, http.StatusUnprocessableEntity)
	ann.do("PUT", "/v1/workspaces/ann", `{"hosts":null}`, http.StatusForbidden)
	ann.do("GET", "/v1/sign-up", "", http.StatusForbidden)
	ann.do("PUT", "/v1/sign-up", signUpOpen, http.StatusForbidden)
}

func TestSignUpOfAKnownAddress(t *testing.T) {
	admin, s := newClient(t)
	admin.handler = handlerWith(t, s, withSignUp)
	admin.do("PUT", "/v1/sign-up", signUpOpen, http.StatusOK)
	stranger := admin.as("nobody")
	stranger.do("POST", "/v1/sign-up/requests", `{"email":"ann@example.com"}`, http.StatusNoContent)
	code := link(t, s)
	admin.do("POST", "/v1/users", `{"name":"ann","password":"correct horse battery","email":"ann@example.com"}`, http.StatusCreated)
	stranger.do("POST", "/v1/sign-up/accounts", `{"code":"`+code+`","name":"ann2","password":"correct horse battery"}`, http.StatusConflict)

	admin.do("POST", "/v1/users", `{"name":"bob","password":"correct horse battery","email":"bob@example.com"}`, http.StatusCreated)
	stranger.do("POST", "/v1/sign-up/requests", `{"email":"bob@example.com"}`, http.StatusNoContent)
	if _, err := s.TakeEmail(t.Context()); err != nil { // the one of Ann may come back first
		t.Error(err)
	}
}

func TestSignUpRefusesWhatIsWrong(t *testing.T) {
	admin, s := newClient(t)
	const path = "/v1/sign-up"
	closed := admin.do("PUT", path, signUpOpen, http.StatusUnprocessableEntity)
	if got := problem(closed); got != "enabled" {
		t.Errorf("without emails, the problem is %q", got)
	}
	admin.handler = handlerWith(t, s, withSignUp)
	for want, body := range map[string]string{
		"email_domains[0]": `{"email_domains":["ann@example.com"]}`,
		"email_domains":    `{"enabled":true,"host_domain":"apis.example.com"}`,
		"host_domain":      `{"enabled":true,"email_domains":["example.com"]}`,
		"cluster":          `{"cluster":"missing"}`,
		"plugins.0":        `{"plugins":["missing"]}`,
	} {
		if got := problem(admin.do("PUT", path, body, http.StatusUnprocessableEntity)); got != want {
			t.Errorf("%s: the problem is %q", body, got)
		}
	}
	for _, domain := range []string{"not a host", "*.example.com", strings.Repeat("a.", 100) + "com"} {
		if got := problem(admin.do("PUT", path, `{"host_domain":"`+domain+`"}`, http.StatusUnprocessableEntity)); got != "host_domain" {
			t.Errorf("%s: the problem is %q", domain, got)
		}
	}
	admin.do("PUT", path, `{`, http.StatusUnprocessableEntity)

	admin.do("PUT", path, signUpOpen, http.StatusOK)
	for _, body := range []string{`{`, `{"email":"ann"}`, `{"email":"ann@example.org"}`, `{"email":"\"a@example.com\"@example.org"}`} {
		admin.do("POST", path+"/requests", body, http.StatusUnprocessableEntity)
	}
	admin.do("POST", path+"/requests", `{"email":"ann@example.com"}`, http.StatusNoContent)
	start := `{"code":"` + link(t, s) + `",`
	for _, body := range []string{
		`{`, start + `"name":"Ann.B","password":"correct horse battery"}`, start + `"name":"admin-token","password":"correct horse battery"}`,
		start + `"name":"ann","password":"short"}`, start + `"name":"ann","password":"correct horse battery","last_name":"a\u0000"}`,
	} {
		admin.do("POST", path+"/accounts", body, http.StatusUnprocessableEntity)
	}
	// The server of the emails is gone: the settings stay, and nobody signs up.
	admin.handler = handlerWith(t, s, func(*adminapi.Options) {})
	admin.do("POST", path+"/accounts", start+`"name":"ann","password":"correct horse battery"}`, http.StatusNotFound)
	if got := admin.do("GET", path, "", http.StatusOK); got["enabled"] != true || got["available"] != false {
		t.Errorf("%v", got)
	}
}

func TestSignUpWithTheIdentityProvider(t *testing.T) {
	c, s, provider := newSingleSignOn(t)
	const (
		callback = "/v1/session/oidc/callback?state="
		portal   = "https://soaig.test/portal/"
		accounts = "/v1/sign-up/accounts"
	)
	c.handler = handlerWith(t, s, func(o *adminapi.Options) {
		o.PortalAddress = portal
		o.SingleSignOn = &adminapi.SingleSignOn{Provider: provider, Name: "Company", Portal: portal}
	})
	provider.person.Email = "Ada@Example.com"
	refused := func(why string) {
		t.Helper()
		if got := c.follow(callback + challenge()); got != portal+"#error=no_role" {
			t.Errorf("%s: sent to %s", why, got)
		}
	}
	refused("closed")
	c.do("PUT", "/v1/sign-up", signUpOpen, http.StatusOK) // no email is needed
	if got := c.do("GET", "/v1/session/methods", "", http.StatusOK)["sign_up"].(map[string]any); got["emails"] != false {
		t.Errorf("%v", got)
	}
	c.do("POST", "/v1/sign-up/requests", `{"email":"ann@example.com"}`, http.StatusNotFound)
	provider.person.EmailDenied = true
	refused("an address that nobody checked")
	provider.person.EmailDenied, provider.person.Email = false, "ada@example.org"
	refused("another domain")
	provider.person.Email = "Ada@Example.com"

	code, invited := strings.CutPrefix(c.follow(callback+challenge()), portal+"#new-workspace=")
	if !invited {
		t.Fatal("the person may not sign up")
	}
	account := func(name, verifier string) string {
		return `{"code":"` + code + `","verifier":"` + verifier + `","name":"` + name + `"}`
	}
	c.do("POST", accounts, account("ada", "another"), http.StatusUnauthorized)
	c.do("POST", accounts, account("Ada L", verifier), http.StatusUnprocessableEntity)
	c.do("POST", accounts, account("default", verifier), http.StatusUnprocessableEntity)
	session := c.do("POST", accounts, account("ada", verifier), http.StatusCreated)
	c.do("POST", accounts, account("ada2", verifier), http.StatusUnauthorized)
	ada := c.as(session["token"].(string))
	if me := ada.do("GET", "/v1/me", "", http.StatusOK); me["name"] != "ada@example.com" || me["external"] != true || me["roles"].(map[string]any)["ada"] != "editor" {
		t.Errorf("%v", me)
	}
	ada.do("POST", "/v1/workspaces/ada/services", `{"name":"orders","host":"orders.internal"}`, http.StatusCreated)
	c.comeBack() // the next time, the door is open
}

// brokenSignUp fails from one step on.
type brokenSignUp struct {
	fakeStore
	settings, requested, accepted error
}

func (b brokenSignUp) SignUp(context.Context) (store.SignUp, error) {
	return store.SignUp{Enabled: true, EmailDomains: []string{"example.com"}, HostDomain: "example.com"}, b.settings
}
func (brokenSignUp) PutSignUp(context.Context, store.SignUp) error { return errBroken }
func (brokenSignUp) RequestSignUp(context.Context, string, store.Email, store.Email) error {
	return store.ErrTooManySignUps
}
func (b brokenSignUp) SignUpRequested(context.Context, string) (bool, error) {
	return true, b.requested
}
func (b brokenSignUp) AcceptSignUp(context.Context, string, string, store.Profile, string) error {
	return b.accepted
}
func (brokenSignUp) AcceptExternalUser(context.Context, store.ExternalUser, store.SignInCode) error {
	return store.ErrNoRole
}
func (brokenSignUp) OpenSession(context.Context, string, string, time.Time) error { return errBroken }
func (brokenSignUp) UserFactors(context.Context, string) (store.UserFactors, error) {
	return store.UserFactors{}, nil
}

func TestSignUpWithoutDatabase(t *testing.T) {
	with := func(s brokenSignUp) client { return client{t: t, handler: handlerWith(t, s, withSignUp)} }
	const account = `{"code":"x","name":"ann","password":"correct horse battery"}`
	lost := with(brokenSignUp{settings: errBroken})
	lost.do("GET", "/v1/sign-up", "", http.StatusInternalServerError)
	lost.do("GET", "/v1/session/methods", "", http.StatusInternalServerError)
	lost.do("POST", "/v1/sign-up/accounts", account, http.StatusInternalServerError)
	with(brokenSignUp{}).do("PUT", "/v1/sign-up", signUpOpen, http.StatusInternalServerError)
	with(brokenSignUp{fakeStore: fakeStore{catalogError: errBroken}}).do("PUT", "/v1/sign-up", signUpOpen, http.StatusInternalServerError)
	with(brokenSignUp{}).do("POST", "/v1/sign-up/requests", `{"email":"ann@example.com"}`, http.StatusTooManyRequests)
	for _, s := range []brokenSignUp{{requested: errBroken}, {accepted: errBroken}, {}} {
		with(s).do("POST", "/v1/sign-up/accounts", account, http.StatusInternalServerError)
	}
	external := brokenSignUp{fakeStore: fakeStore{}, settings: errBroken}
	provider := &fakeProvider{person: oidc.Person{Subject: "1", Name: "ada"}}
	response := client{t: t, handler: handlerWith(t, external, func(o *adminapi.Options) {
		o.SingleSignOn = &adminapi.SingleSignOn{Provider: provider, Portal: portalAddress}
	})}.follow("/v1/session/oidc/callback")
	if response != portalAddress+"#error=provider_refused" {
		t.Errorf("sent to %s", response)
	}
	// The link was used, or the sign-up was closed, at the same time.
	with(brokenSignUp{accepted: store.ErrNotFound}).do("POST", "/v1/sign-up/accounts", account, http.StatusUnauthorized)
}
