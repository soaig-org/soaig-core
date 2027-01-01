package adminapi_test

import (
	"context"
	"encoding/base32"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/password"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/controlplane/totp"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/keyring"
)

const (
	secondFactor = "/v1/second-factor"
	answerPath   = "/v1/session/second-factor"
	myApp        = "/v1/me/authenticator"
)

// protected is a control plane that can check every factor, and its clock.
type protected struct {
	client
	store *store.Store
	clock *time.Time
}

func newProtected(t *testing.T, methods string, change ...func(*adminapi.Options)) protected {
	t.Helper()
	admin, s := newClient(t)
	keys, err := keyring.Parse(keyring.Generate())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseKeys(t.Context(), keys); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	admin.handler = handlerWith(t, s, func(o *adminapi.Options) {
		withSignUp(o)
		o.Now = func() time.Time { return clock }
		for _, apply := range change {
			apply(o)
		}
	})
	admin.do("PUT", secondFactor, `{"methods":`+methods+`}`, http.StatusOK)
	return protected{admin, s, &clock}
}

func (p protected) user(name, email string) {
	p.t.Helper()
	p.do("POST", "/v1/users", fmt.Sprintf(`{"name":%q,"password":%q,"email":%q}`, name, goodPassword, email), http.StatusCreated)
}

// begin gives the right password, and returns the challenge.
func (p protected) begin(name string, status int) map[string]any {
	p.t.Helper()
	return p.do("POST", "/v1/session", fmt.Sprintf(`{"name":%q,"password":%q}`, name, goodPassword), status)
}

func (p protected) answer(challenge map[string]any, code string, status int) map[string]any {
	p.t.Helper()
	return p.do("POST", answerPath, reply(challenge, code), status)
}

func reply(challenge map[string]any, code string) string {
	return fmt.Sprintf(`{"challenge":%q,"code":%q}`, challenge["challenge"], code)
}

// app is the authenticator application of a user.
type app struct {
	secret []byte
	clock  *time.Time
}

func (p protected) scan(challenge map[string]any) app {
	p.t.Helper()
	address, err := url.Parse(challenge["setup"].(map[string]any)["uri"].(string))
	if err != nil {
		p.t.Fatal(err)
	}
	secret, err := base32.StdEncoding.DecodeString(address.Query().Get("secret"))
	if err != nil {
		p.t.Fatal(err)
	}
	return app{secret, p.clock}
}

func (a app) code() string { return totp.Code(a.secret, a.clock.Unix()/30) }

func (p protected) later(duration time.Duration) { *p.clock = p.clock.Add(duration) }

// emailed returns the code of the next email.
func (p protected) emailed(address string) string {
	p.t.Helper()
	email, err := p.store.TakeEmail(p.t.Context())
	if err != nil || email.Recipient != address {
		p.t.Fatalf("%+v, %v", email, err)
	}
	if err := p.store.DeleteEmail(p.t.Context(), email.ID); err != nil {
		p.t.Fatal(err)
	}
	return regexp.MustCompile(`\d{6}`).FindString(email.Body)
}

func recoveryOf(answer map[string]any) []any {
	codes, _ := answer["recovery_codes"].([]any)
	return codes
}

func TestSignInWithAnApplication(t *testing.T) {
	p := newProtected(t, `["app"]`)
	p.user("ada", "")
	first := p.begin("ada", http.StatusAccepted)
	if first["method"] != "app" || !strings.Contains(first["setup"].(map[string]any)["uri"].(string), "Soaig:ada@soaig.example.com") {
		t.Errorf("%v", first)
	}
	phone := p.scan(first)
	if got := problem(p.answer(first, "000000", http.StatusUnprocessableEntity)); got != "code" {
		t.Errorf("the problem is %q", got)
	}
	code := phone.code()
	entered := p.answer(first, code[:3]+" "+code[3:], http.StatusCreated)
	recovery := recoveryOf(entered)
	if len(recovery) != 10 {
		t.Fatalf("%v", entered)
	}
	p.answer(first, code, http.StatusUnauthorized) // a challenge is answered once
	me := p.as(entered["token"].(string)).do("GET", "/v1/me", "", http.StatusOK)
	if got := me["authenticator"].(map[string]any); got["active"] != true || got["recovery_codes"] != 10.0 {
		t.Errorf("%v", me)
	}

	second := p.begin("ada", http.StatusAccepted)
	if second["setup"] != nil {
		t.Error("a password alone gives another application")
	}
	p.answer(second, code, http.StatusUnprocessableEntity) // a code works once
	p.later(30 * time.Second)
	if got := p.answer(second, phone.code(), http.StatusCreated); got["recovery_codes"] != nil {
		t.Errorf("%v", got)
	}

	lost := strings.ToLower(strings.ReplaceAll(recovery[0].(string), "-", " "))
	p.answer(p.begin("ada", http.StatusAccepted), lost, http.StatusCreated)
	p.answer(p.begin("ada", http.StatusAccepted), lost, http.StatusUnprocessableEntity)

	if got := p.do("GET", "/v1/users/ada", "", http.StatusOK); got["authenticator"] != true {
		t.Errorf("%v", got)
	}
	trace := fmt.Sprint(p.do("GET", "/v1/audit?kind=user&name=ada&author=ada", "", http.StatusOK))
	if !strings.Contains(trace, "authenticator_changed:true") || !strings.Contains(trace, "recovery_code_used:true") {
		t.Errorf("%s", trace)
	}
}

func TestSignInWithAnEmail(t *testing.T) {
	p := newProtected(t, `["email"]`)
	p.user("ada", "ada@example.com")
	first := p.begin("ada", http.StatusAccepted)
	if first["method"] != "email" || first["sent_to"] != "a…@example.com" || first["setup"] != nil {
		t.Errorf("%v", first)
	}
	code := p.emailed("ada@example.com")
	second := p.begin("ada", http.StatusAccepted)
	other := p.emailed("ada@example.com")
	if other != code { // one chance in a million
		p.answer(second, code, http.StatusUnprocessableEntity)
	}
	session := p.answer(first, " "+code+" ", http.StatusCreated)
	if me := p.as(session["token"].(string)).do("GET", "/v1/me", "", http.StatusOK); me["authenticator"] != nil {
		t.Errorf("%v", me)
	}

	for range 4 {
		p.begin("ada", http.StatusAccepted)
	}
	p.begin("ada", http.StatusTooManyRequests)

	p.user("bob", "")
	p.begin("bob", http.StatusForbidden)
	if got := p.do("GET", secondFactor, "", http.StatusOK); got["users_without_email"] != 1.0 || len(got["available"].([]any)) != 2 {
		t.Errorf("%v", got)
	}
}

// With both, an email tells who adds the application: the password alone does not.
func TestAnEmailComesBeforeTheFirstApplication(t *testing.T) {
	p := newProtected(t, `["email","app","app"]`)
	p.user("ada", "ada@example.com")
	challenge := p.begin("ada", http.StatusAccepted)
	if challenge["method"] != "email" {
		t.Fatalf("%v", challenge)
	}
	session := p.answer(challenge, p.emailed("ada@example.com"), http.StatusCreated)
	ada := p.as(session["token"].(string))
	if me := ada.do("GET", "/v1/me", "", http.StatusOK); me["authenticator"].(map[string]any)["active"] != false {
		t.Errorf("%v", me)
	}
	if got := problem(ada.do("POST", myApp, `{"password":"wrong"}`, http.StatusUnprocessableEntity)); got != "password" {
		t.Errorf("the problem is %q", got)
	}
	ada.do("POST", myApp, `{`, http.StatusUnprocessableEntity)
	ada.do("PUT", myApp, `{`, http.StatusUnprocessableEntity)
	asked := ada.do("POST", myApp, fmt.Sprintf(`{"password":%q}`, goodPassword), http.StatusCreated)
	phone := p.scan(asked)
	ada.do("PUT", myApp, reply(asked, "000000"), http.StatusUnprocessableEntity)
	if got := ada.do("PUT", myApp, reply(asked, phone.code()), http.StatusOK); len(recoveryOf(got)) != 10 {
		t.Errorf("%v", got)
	}
	next := p.begin("ada", http.StatusAccepted)
	if next["method"] != "app" {
		t.Errorf("%v", next)
	}
	ada.do("PUT", myApp, reply(next, phone.code()), http.StatusUnprocessableEntity)
	p.later(30 * time.Second)
	ada.do("PUT", myApp, reply(next, phone.code()), http.StatusNotFound) // a sign in adds nothing here

	expires := time.Now().Add(time.Hour).Format(time.RFC3339)
	script := ada.do("POST", "/v1/me/tokens", fmt.Sprintf(`{"name":"ci","expires_at":%q}`, expires), http.StatusCreated)
	p.as(script["token"].(string)).do("POST", myApp, fmt.Sprintf(`{"password":%q}`, goodPassword), http.StatusForbidden)
	p.do("POST", myApp, `{}`, http.StatusForbidden)

	p.do("PUT", secondFactor, `{"methods":[]}`, http.StatusOK)
	ada.do("POST", myApp, fmt.Sprintf(`{"password":%q}`, goodPassword), http.StatusConflict)
	p.begin("ada", http.StatusCreated)
}

func TestCodesCannotBeGuessed(t *testing.T) {
	p := newProtected(t, `["app"]`)
	p.user("ada", "")
	challenge := p.begin("ada", http.StatusAccepted)
	phone := p.scan(challenge)
	for range 5 {
		p.answer(challenge, "000000", http.StatusUnprocessableEntity)
	}
	p.answer(challenge, phone.code(), http.StatusTooManyRequests)
	// Another sign in does not give other chances. An administrator does.
	p.answer(p.begin("ada", http.StatusAccepted), "000000", http.StatusTooManyRequests)
	p.do("DELETE", "/v1/users/ada/authenticator", "", http.StatusNoContent)
	p.answer(challenge, phone.code(), http.StatusUnauthorized)
	again := p.begin("ada", http.StatusAccepted)
	p.answer(again, p.scan(again).code(), http.StatusCreated)
}

func TestAnAdministratorRemovesALostApplication(t *testing.T) {
	p := newProtected(t, `["app"]`)
	p.user("ada", "")
	challenge := p.begin("ada", http.StatusAccepted)
	ada := p.as(p.answer(challenge, p.scan(challenge).code(), http.StatusCreated)["token"].(string))
	ada.do("DELETE", "/v1/users/ada/authenticator", "", http.StatusForbidden)
	p.do("DELETE", "/v1/users/none/authenticator", "", http.StatusNotFound)
	p.do("DELETE", "/v1/users/ada/authenticator", "", http.StatusNoContent)
	ada.do("GET", "/v1/me", "", http.StatusUnauthorized)
	if again := p.begin("ada", http.StatusAccepted); again["setup"] == nil {
		t.Errorf("%v", again)
	}
}

func TestChooseTheSecondFactor(t *testing.T) {
	p := newProtected(t, `[]`)
	root := p.signIn("root", `"administrator":true`)
	other := p.open("root", goodPassword)
	if got := problem(root.do("PUT", secondFactor, `{"methods":["email"]}`, http.StatusUnprocessableEntity)); got != "methods" {
		t.Errorf("an administrator locks themselves out: %q", got)
	}
	for _, body := range []string{`{`, `{}`, `{"methods":["sms"]}`} {
		root.do("PUT", secondFactor, body, http.StatusUnprocessableEntity)
	}
	root.do("PUT", secondFactor, `{"methods":["app"]}`, http.StatusOK)
	root.do("GET", "/v1/me", "", http.StatusOK)
	other.do("GET", "/v1/me", "", http.StatusUnauthorized)
	trace := fmt.Sprint(root.do("GET", "/v1/audit?kind=second_factor", "", http.StatusOK))
	if !strings.Contains(trace, "author:root") || !strings.Contains(trace, "after:map[methods:[app]]") {
		t.Errorf("%s", trace)
	}

	// What checked the codes is gone: the password alone still opens nothing.
	_, bare := newClient(t)
	c := client{t: t, handler: handler(t, bare, nil)}
	for method, needed := range map[string]string{"app": "encryption.key", "email": "SOAIG_SMTP_SERVER"} {
		if got := fmt.Sprint(c.do("PUT", secondFactor, `{"methods":["`+method+`"]}`, http.StatusUnprocessableEntity)); !strings.Contains(got, needed) {
			t.Errorf("%s: %s", method, got)
		}
	}
	challenge := p.begin("root", http.StatusAccepted)
	code := p.scan(challenge).code()
	if err := p.store.UseKeys(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	p.answer(challenge, code, http.StatusForbidden)
	p.begin("root", http.StatusForbidden)
}

func TestSignUpWithASecondFactor(t *testing.T) {
	p := newProtected(t, `["email"]`)
	p.do("PUT", "/v1/sign-up", signUpOpen, http.StatusOK)
	join := func(name string, status int) map[string]any {
		t.Helper()
		p.do("POST", "/v1/sign-up/requests", `{"email":"`+name+`@example.com"}`, http.StatusNoContent)
		code := link(t, p.store)
		return p.do("POST", "/v1/sign-up/accounts", fmt.Sprintf(`{"code":%q,"name":%q,"password":%q}`, code, name, goodPassword), status)
	}
	// The link already proved the address.
	join("ann", http.StatusCreated)
	p.do("PUT", secondFactor, `{"methods":["app"]}`, http.StatusOK)
	challenge := join("bob", http.StatusAccepted)
	p.answer(challenge, p.scan(challenge).code(), http.StatusCreated)
}

// Whoever runs the command holds the machine.
func TestAdminLinkReplacesALostApplication(t *testing.T) {
	p := newProtected(t, `["app"]`)
	p.user("ada", "")
	challenge := p.begin("ada", http.StatusAccepted)
	p.answer(challenge, p.scan(challenge).code(), http.StatusCreated)
	code, hash := apikey.Generate()
	if err := p.store.CreateAdminLink(t.Context(), hash); err != nil {
		t.Fatal(err)
	}
	session := p.do("POST", adminLinkPath, administratorNamed("ada", code), http.StatusCreated)
	me := p.as(session["token"].(string)).do("GET", "/v1/me", "", http.StatusOK)
	if me["authenticator"].(map[string]any)["active"] != false {
		t.Errorf("%v", me)
	}
}

// brokenFactors fails after the password.
type brokenFactors struct{ brokenAccounts }

func (brokenFactors) KeepsCertificates() bool { return true }
func (brokenFactors) UserFactors(context.Context, string) (store.UserFactors, error) {
	return store.UserFactors{Accepted: []store.Factor{store.FactorApp}}, nil
}
func (brokenFactors) OpenChallenge(context.Context, store.Challenge) error { return errBroken }
func (brokenFactors) AnswerChallenge(context.Context, store.Answer, store.Session) (store.Answered, error) {
	return store.Answered{}, errBroken
}
func (brokenFactors) SecondFactor(context.Context) (store.SecondFactor, error) {
	return store.SecondFactor{}, errBroken
}
func (brokenFactors) PutSecondFactor(context.Context, []store.Factor, string) error { return errBroken }

func TestSecondFactorFailures(t *testing.T) {
	broken := brokenFactors{brokenAccounts{hash: password.Hash(goodPassword)}}
	c := client{t: t, handler: handler(t, broken, nil)}
	signIn := fmt.Sprintf(`{"name":"ada","password":%q}`, goodPassword)
	c.do("POST", "/v1/session", signIn, http.StatusInternalServerError)
	c.do("POST", answerPath, `{"challenge":"x","code":"y"}`, http.StatusInternalServerError)
	c.do("POST", answerPath, `{`, http.StatusUnprocessableEntity)
	c.do("GET", secondFactor, "", http.StatusInternalServerError)
	c.do("PUT", secondFactor, `{"methods":["app"]}`, http.StatusInternalServerError)
	c.as("session").do("POST", myApp, fmt.Sprintf(`{"password":%q}`, goodPassword), http.StatusInternalServerError)
}

func TestANewInstallationAsksForAnApplication(t *testing.T) {
	c, _, _ := newInstallation(t)
	if required := c.do("GET", secondFactor, "", http.StatusOK)["methods"]; fmt.Sprint(required) != "[app]" {
		t.Errorf("got %v", required)
	}
}
