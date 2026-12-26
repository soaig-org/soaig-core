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
	"github.com/soaig-org/soaig-core/internal/apikey"
)

func TestSignInsReachTheSIEM(t *testing.T) {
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
	defer product.Close()
	receiver, err := siem.NewReceiver(siem.Settings{URL: product.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, s := newClient(t)
	logger := slog.New(slog.DiscardHandler)
	signIns := &siem.SignIns{Store: s, Logger: logger}
	sender := siem.Sender{Store: s, SignIns: signIns, Receiver: receiver, Logger: logger}
	pass := func() {
		t.Helper()
		if err := sender.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	pass() // what came before is no news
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
	c.do("PUT", "/v1/sign-up", signUpOpen, http.StatusOK)
	c.do("POST", "/v1/sign-up/requests", `{"email":"cyd@example.com"}`, http.StatusNoContent)
	c.do("POST", "/v1/sign-up/accounts", `{"code":"`+link(t, s)+`","name":"cyd","password":"`+strings.Repeat("p", 12)+`"}`, http.StatusCreated)
	code, hash := apikey.Generate()
	c.do("POST", adminLinkPath, administratorNamed("secret", code), http.StatusUnauthorized)
	if err := s.CreateAdminLink(t.Context(), hash); err != nil {
		t.Fatal(err)
	}
	c.do("POST", adminLinkPath, administratorNamed("dan", code), http.StatusCreated)
	pass()

	want := slices.Concat(slices.Repeat([]string{"password ada wrong_password 192.0.2.1"}, 5), []string{
		"password unknown too_many_attempts 192.0.2.1", "password unknown wrong_password 192.0.2.1", "oidc unknown no_role 192.0.2.1",
		"admin_link unknown wrong_link 192.0.2.1",
		"password ada  192.0.2.1", "oidc bob  192.0.2.1", "password cyd  192.0.2.1", "admin_link dan  192.0.2.1",
	})
	if !slices.Equal(received, want) {
		t.Errorf("got  %q\nwant %q", received, want)
	}
}
