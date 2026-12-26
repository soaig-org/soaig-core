package adminapi_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
)

const adminLinkPath = "/v1/session/admin-link"

func administratorNamed(name, code string) string {
	return `{"code":"` + code + `","name":"` + name + `","password":"` + strings.Repeat("p", 12) + `"}`
}

func TestFirstAdministrator(t *testing.T) {
	c, s := newClient(t)
	c.handler = handlerWith(t, s, func(o *adminapi.Options) { o.Token = "" })
	stranger := c.as("")
	methods := stranger.do("GET", "/v1/session/methods", "", http.StatusOK)
	if methods["first_administrator"] != true || methods["admin_token"] != false {
		t.Errorf("%v", methods)
	}
	stranger.do("GET", "/v1/me", "", http.StatusUnauthorized)

	code, hash := apikey.Generate()
	stranger.do("POST", adminLinkPath, administratorNamed("ada", code), http.StatusUnauthorized)
	if err := s.CreateAdminLink(t.Context(), hash); err != nil {
		t.Fatal(err)
	}
	stranger.do("POST", adminLinkPath, `{"unknown":1}`, http.StatusUnprocessableEntity)
	for _, name := range []string{"", "admin-token", "admin-link"} {
		if got := problem(stranger.do("POST", adminLinkPath, administratorNamed(name, code), http.StatusUnprocessableEntity)); got != "name" {
			t.Errorf("%q is a problem of %q", name, got)
		}
	}
	stranger.do("POST", adminLinkPath, `{"code":"`+code+`","name":"ada","password":"short"}`, http.StatusUnprocessableEntity)
	session := stranger.do("POST", adminLinkPath, administratorNamed("ada", code), http.StatusCreated)
	stranger.do("POST", adminLinkPath, administratorNamed("bob", code), http.StatusUnauthorized)

	ada := c.as(session["token"].(string))
	if me := ada.do("GET", "/v1/me", "", http.StatusOK); me["name"] != "ada" || me["administrator"] != true {
		t.Errorf("%v", me)
	}
	entries := ada.do("GET", "/v1/audit?kind=user", "", http.StatusOK)["items"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["author"] != "admin-link" {
		t.Errorf("%v", entries)
	}
	if methods := stranger.do("GET", "/v1/session/methods", "", http.StatusOK); methods["first_administrator"] != false {
		t.Errorf("%v", methods)
	}
}

// brokenLinks fails at one step of the use of a link.
type brokenLinks struct {
	adminapi.Store
	users, works, use, session error
}

func (b brokenLinks) HasUsers(context.Context) (bool, error)               { return false, b.users }
func (b brokenLinks) AdminLinkWorks(context.Context, string) (bool, error) { return true, b.works }
func (b brokenLinks) UseAdminLink(context.Context, string, string, string) error {
	return b.use
}

func (b brokenLinks) SignUp(context.Context) (store.SignUp, error) { return store.SignUp{}, nil }

func (b brokenLinks) OpenSession(context.Context, string, string, time.Time) error {
	return b.session
}

func TestAdminLinkFailures(t *testing.T) {
	failure := errors.New("the database is down")
	for name, test := range map[string]struct {
		store  brokenLinks
		status int
	}{
		"reading the link":    {brokenLinks{works: failure}, http.StatusInternalServerError},
		"using the link":      {brokenLinks{use: failure}, http.StatusInternalServerError},
		"used in between":     {brokenLinks{use: store.ErrNotFound}, http.StatusUnauthorized},
		"external account":    {brokenLinks{use: store.ErrExternal}, http.StatusConflict},
		"opening the session": {brokenLinks{session: failure}, http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			c := client{t: t, handler: handler(t, test.store, nil)}
			c.do("POST", adminLinkPath, administratorNamed("ada", "code"), test.status)
		})
	}
	c := client{t: t, handler: handler(t, brokenLinks{users: failure}, nil)}
	c.do("GET", "/v1/session/methods", "", http.StatusInternalServerError)
}
