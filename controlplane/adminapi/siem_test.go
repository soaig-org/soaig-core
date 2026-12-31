package adminapi_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/oidc"
	"github.com/soaig-org/soaig-core/controlplane/siem"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
)

// newSIEM gives where the sign ins go, and a function that sends them and returns all of them.
func newSIEM(t *testing.T, s *store.Store) (*siem.SignIns, func() []string) {
	t.Helper()
	var received []string
	product := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "secret") {
			t.Errorf("what a stranger types must not leave: %s", body)
		}
		var events []struct {
			Class  int    `json:"class_uid"`
			Reason string `json:"status_detail"`
			User   struct{ Name string }
			Method string              `json:"auth_protocol"`
			Source struct{ IP string } `json:"src_endpoint"`
		}
		if err := json.Unmarshal(body, &events); err != nil {
			t.Error(err)
		}
		for _, e := range events {
			if e.Class == 3002 {
				received = append(received, strings.Join([]string{e.Method, e.User.Name, e.Reason, e.Source.IP}, " "))
			}
		}
	}))
	t.Cleanup(product.Close)
	receiver, err := siem.NewReceiver(siem.Settings{URL: product.URL})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	signIns := &siem.SignIns{Store: s, Logger: logger}
	sender := siem.Sender{Store: s, SignIns: signIns, Receiver: receiver, Logger: logger}
	pass := func() []string {
		t.Helper()
		if err := sender.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
		return received
	}
	pass() // what came before is no news
	return signIns, pass
}

func TestSignInsReachTheSIEM(t *testing.T) {
	_, s := newClient(t)
	signIns, pass := newSIEM(t, s)
	provider := &fakeProvider{person: oidc.Person{Subject: "issuer 1", Name: "bob", Groups: []string{"/team/admin"}}}
	c := client{t: t, handler: handlerWith(t, s, func(o *adminapi.Options) {
		withSignUp(o)
		o.SignIns = signIns
		o.SingleSignOn = &adminapi.SingleSignOn{Provider: provider, Name: "Company", Portal: "https://soaig.test/portal/"}
	})}

	c.signIn("ada", `"roles":{}`)
	for _, status := range []int{401, 401, 401, 401, 401, 429} {
		c.do("POST", "/v1/session", `{"name":"ada","password":"secret"}`, status)
	}
	c.do("POST", "/v1/session", `{"name":"secret","password":"x"}`, http.StatusUnauthorized)
	c.follow("/v1/session/oidc/callback?state=" + challenge())
	c.do("PUT", "/v1/groups/%2Fteam%2Fadmin", `{"administrator":true,"roles":{}}`, http.StatusOK)
	c.do("POST", "/v1/session", `{"code":"`+c.comeBack()+`","verifier":"`+verifier+`"}`, http.StatusCreated)
	c.do("POST", "/v1/session", `{"code":"secret","verifier":"`+verifier+`"}`, http.StatusUnauthorized)
	c.do("PUT", "/v1/sign-up", signUpOpen, http.StatusOK)
	c.do("POST", "/v1/sign-up/requests", `{"email":"cyd@example.com"}`, http.StatusNoContent)
	c.do("POST", "/v1/sign-up/accounts", `{"code":"`+link(t, s)+`","name":"cyd","password":"`+goodPassword+`"}`, http.StatusCreated)
	code, hash := apikey.Generate()
	c.do("POST", adminLinkPath, administratorNamed("secret", code), http.StatusUnauthorized)
	if err := s.CreateAdminLink(t.Context(), hash); err != nil {
		t.Fatal(err)
	}
	c.do("POST", adminLinkPath, administratorNamed("dan", code), http.StatusCreated)
	received := pass()

	want := slices.Concat(slices.Repeat([]string{"password ada wrong_password 192.0.2.1"}, 5), []string{
		"password unknown too_many_attempts 192.0.2.1", "password unknown wrong_password 192.0.2.1", "oidc unknown no_role 192.0.2.1",
		"oidc unknown wrong_code 192.0.2.1", "admin_link unknown wrong_link 192.0.2.1",
		"password ada  192.0.2.1", "oidc bob  192.0.2.1", "password cyd  192.0.2.1", "admin_link dan  192.0.2.1",
	})
	if !slices.Equal(received, want) {
		t.Errorf("got  %q\nwant %q", received, want)
	}
}

func TestSignInsAreInTheLog(t *testing.T) {
	var logs strings.Builder
	_, s := newClient(t)
	c := client{t: t, handler: handlerWith(t, s, func(o *adminapi.Options) { o.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })}
	c.signIn("ada", `"roles":{}`)
	c.do("POST", "/v1/session", `{"name":"ada","password":"secret"}`, http.StatusUnauthorized)
	c.do("POST", "/v1/session", `{"name":"secret","password":"x"}`, http.StatusUnauthorized)
	for _, line := range []string{
		`level=INFO msg="sign in" user=ada method=password client=192.0.2.1`,
		`level=WARN msg="sign in refused" user=ada method=password client=192.0.2.1 reason=wrong_password`,
		`level=WARN msg="sign in refused" user="" method=password client=192.0.2.1 reason=wrong_password`,
	} {
		if !strings.Contains(logs.String(), line) {
			t.Errorf("%s is not in %s", line, &logs)
		}
	}
	if strings.Contains(logs.String(), "secret") {
		t.Errorf("what a stranger types is in %s", &logs)
	}
}

// Whoever counts the lines must not count a refusal twice.
func TestARefusalOfTheProviderIsOneLine(t *testing.T) {
	var logs strings.Builder
	_, s := newClient(t)
	provider := &fakeProvider{person: oidc.Person{Subject: "issuer 1", Name: "bob"}}
	c := client{t: t, handler: handlerWith(t, s, func(o *adminapi.Options) {
		o.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		o.SingleSignOn = &adminapi.SingleSignOn{Provider: provider, Name: "Company", Portal: "https://soaig.test/portal/"}
	})}
	c.follow("/v1/session/oidc/callback?state=" + challenge())
	refusals := slices.DeleteFunc(strings.Split(logs.String(), "\n"), func(line string) bool {
		return !strings.Contains(line, "sign in refused")
	})
	if len(refusals) != 1 || !strings.Contains(refusals[0], "error=") ||
		!strings.Contains(refusals[0], "method=oidc client=192.0.2.1 reason=no_role") {
		t.Errorf("got %q", refusals)
	}
}

func TestSecondFactorReachesTheSIEM(t *testing.T) {
	var pass func() []string
	p := newProtected(t, `["email"]`, func(o *adminapi.Options) {
		o.SignIns, pass = newSIEM(t, o.Store.(*store.Store))
	})
	p.user("cyd", "cyd@example.com")
	p.user("bob", "")
	p.begin("bob", http.StatusForbidden)
	p.answer(p.begin("cyd", http.StatusAccepted), p.emailed("cyd@example.com"), http.StatusCreated)
	asked := p.begin("cyd", http.StatusAccepted)
	for range 5 {
		p.answer(asked, "wrong", http.StatusUnprocessableEntity)
	}
	p.answer(asked, p.emailed("cyd@example.com"), http.StatusTooManyRequests)

	p.user("dan", "dan@example.com")
	for range 5 {
		p.begin("dan", http.StatusAccepted)
	}
	p.begin("dan", http.StatusTooManyRequests)

	want := slices.Concat([]string{"password bob no_second_factor 192.0.2.1"},
		slices.Repeat([]string{"password cyd wrong_code 192.0.2.1"}, 5),
		[]string{"password cyd too_many_codes 192.0.2.1", "password dan too_many_emails 192.0.2.1", "password cyd  192.0.2.1"})
	if received := pass(); !slices.Equal(received, want) {
		t.Errorf("got  %q\nwant %q", received, want)
	}
}
