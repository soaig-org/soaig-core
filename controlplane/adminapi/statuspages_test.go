package adminapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	statusURL  = "/v1/workspaces/default/status-page"
	statusPage = `{"title":"Shop","time_zone":"Europe/Paris","services":[{"service":"orders","name":"Payment"}]}`
)

// visit reads a page as anybody.
func (c client) visit(path string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	c.handler.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
	return response
}

func TestStatusPage(t *testing.T) {
	admin, s := newClient(t)
	admin.handler = handlerWith(t, s, func(o *adminapi.Options) {
		o.Monitoring = true
		o.Addresses.Allowed = []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")} // the one of httptest
	})
	admin.do("POST", "/v1/workspaces/default/services", `{"name":"orders","host":"orders"}`, http.StatusCreated)
	admin.do("GET", statusURL, "", http.StatusNotFound)
	created := admin.do("PUT", statusURL, statusPage, http.StatusOK)
	path := created["path"].(string)
	if created["enabled"] != true || !strings.HasPrefix(path, "/status/") || len(path) < 30 {
		t.Errorf("%v", created)
	}
	if again := admin.do("PUT", statusURL, statusPage, http.StatusOK); again["path"] != path {
		t.Errorf("the link changed: %v", again)
	}
	if got := admin.do("GET", statusURL, "", http.StatusOK); got["path"] != path || got["title"] != "Shop" {
		t.Errorf("%v", got)
	}
	if page := admin.visit(path); page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Payment") {
		t.Errorf("%d %s", page.Code, page.Body)
	}
	// The public is outside the list of addresses. Nothing else opens with the page.
	stranger := httptest.NewRequest("GET", path, nil)
	stranger.RemoteAddr = "203.0.113.9:1"
	for target, want := range map[string]int{path: http.StatusOK, "/v1/users": http.StatusForbidden, "/status/../v1/users": http.StatusTemporaryRedirect} {
		request := stranger.Clone(t.Context())
		request.URL.Path = target
		response := httptest.NewRecorder()
		admin.handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Errorf("%s: got %d", target, response.Code)
		}
	}

	eve := admin.signIn("eve", `"roles":{"default":"editor"}`)
	eve.do("GET", statusURL, "", http.StatusForbidden)
	eve.do("PUT", statusURL, statusPage, http.StatusForbidden)
	eve.do("DELETE", statusURL, "", http.StatusForbidden)
	audit := eve.do("GET", "/v1/audit?workspace=default&kind=status_page", "", http.StatusOK)
	if len(audit["items"].([]any)) != 2 || strings.Contains(compact(audit), strings.TrimPrefix(path, "/status/")) {
		t.Errorf("%s", compact(audit))
	}

	admin.do("DELETE", statusURL, "", http.StatusNoContent)
	admin.do("DELETE", statusURL, "", http.StatusNotFound)
	if renewed := admin.do("PUT", statusURL, statusPage, http.StatusOK); renewed["path"] == path {
		t.Error("the old link works again")
	}
}

func TestStatusPageWithoutMonitoring(t *testing.T) {
	admin, _ := newClient(t)
	admin.do("POST", "/v1/workspaces/default/services", `{"name":"orders","host":"orders"}`, http.StatusCreated)
	created := admin.do("PUT", statusURL, statusPage, http.StatusOK)
	if page := admin.visit(created["path"].(string)); created["enabled"] != false || page.Code != http.StatusNotFound {
		t.Errorf("%v, %d", created, page.Code)
	}
}

func TestInvalidStatusPages(t *testing.T) {
	admin, _ := newClient(t)
	service := admin.do("POST", "/v1/workspaces/default/services", `{"name":"orders","host":"orders"}`, http.StatusCreated)
	for _, change := range [][2]string{
		{`"Shop"`, `" "`}, {`"Shop"`, `"a\nb"`}, {`"Shop"`, `"` + strings.Repeat("é", 101) + `"`}, {"Europe/Paris", "Europe/Nowhere"},
		{"Europe/Paris", "Local"}, {"Europe/Paris", ""}, {`"Payment"`, `""`}, {`"orders"`, `"none"`}, {`"orders"`, `"` + service["id"].(string) + `"`},
		{`[{"service":"orders","name":"Payment"}]`, `[]`}, {`}]`, `},{"service":"orders","name":"Twice"}]`}, {`"title"`, `"other"`},
	} {
		admin.do("PUT", statusURL, strings.Replace(statusPage, change[0], change[1], 1), http.StatusUnprocessableEntity)
	}
	admin.do("PUT", "/v1/workspaces/none/status-page", statusPage, http.StatusNotFound)
}

type brokenPages struct {
	fakeStore
	found error
}

func (brokenPages) PutStatusPage(context.Context, store.StatusPage) (store.StatusPage, error) {
	return store.StatusPage{}, errBroken
}

func (b brokenPages) Get(context.Context, string, config.Kind, string) (config.Entity, error) {
	return config.Entity{Name: "orders"}, b.found
}

func TestStatusPageWithoutDatabase(t *testing.T) {
	for _, s := range []brokenPages{{}, {found: errBroken}} {
		client{t: t, handler: handler(t, s, nil)}.do("PUT", statusURL, statusPage, http.StatusInternalServerError)
	}
}
