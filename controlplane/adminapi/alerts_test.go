package adminapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

func TestAlerts(t *testing.T) {
	admin, s := newClient(t)
	admin.handler = handlerWith(t, s, func(o *adminapi.Options) { o.Emails = true })
	admin.do("POST", "/v1/workspaces", `{"name":"shop"}`, http.StatusCreated)
	eve := admin.signIn("eve", `"roles":{"shop":"editor"}`)
	ann := admin.signIn("ann", `"roles":{"shop":"viewer"}`)

	if got := eve.do("GET", "/v1/workspaces/shop/alerts", "", http.StatusOK); got["min_severity"] != "warning" || len(got["addresses"].([]any)) != 0 || got["enabled"] != true {
		t.Errorf("%v", got)
	}
	eve.do("PUT", "/v1/workspaces/shop/alerts", `{"addresses":["b@example.com","a@example.com","b@example.com"],"min_severity":"critical"}`, http.StatusOK)
	got := eve.do("GET", "/v1/workspaces/shop/alerts", "", http.StatusOK)
	if addresses := got["addresses"].([]any); len(addresses) != 2 || addresses[0] != "a@example.com" || got["min_severity"] != "critical" {
		t.Errorf("%v", got)
	}
	email, err := s.TakeEmail(t.Context())
	if err != nil || email.Recipient != "a@example.com" || !strings.Contains(email.Subject, "workspace shop") {
		t.Errorf("%+v, %v", email, err)
	}

	if audit := eve.do("GET", "/v1/audit?workspace=shop&kind=alerts", "", http.StatusOK); len(audit["items"].([]any)) != 1 {
		t.Errorf("%v", audit)
	}
	ann.do("GET", "/v1/workspaces/shop/alerts", "", http.StatusForbidden)
	eve.do("GET", "/v1/alerts", "", http.StatusForbidden)
	eve.do("PUT", "/v1/alerts", `{"addresses":[]}`, http.StatusForbidden)
	admin.do("PUT", "/v1/alerts", `{"addresses":["root@example.com"]}`, http.StatusOK)
	if got := admin.do("GET", "/v1/alerts", "", http.StatusOK); got["addresses"].([]any)[0] != "root@example.com" {
		t.Errorf("%v", got)
	}
	admin.do("GET", "/v1/workspaces/none/alerts", "", http.StatusNotFound)
	admin.do("PUT", "/v1/workspaces/none/alerts", `{"addresses":[]}`, http.StatusNotFound)
	many, _ := json.Marshal(map[string]any{"addresses": make([]string, 21)})
	for _, body := range []string{string(many), `{"addresses":["Ann <a@example.com>"]}`, `{"addresses":[],"min_severity":"high"}`} {
		admin.do("PUT", "/v1/alerts", body, http.StatusUnprocessableEntity)
	}
	admin.do("PUT", "/v1/alerts", `{`, http.StatusUnprocessableEntity)
}

// Without a server, nothing waits for one that would come months later.
func TestAlertsWithoutServer(t *testing.T) {
	admin, s := newClient(t)
	if got := admin.do("PUT", "/v1/alerts", `{"addresses":["a@example.com"]}`, http.StatusOK); got["enabled"] != false {
		t.Errorf("%v", got)
	}
	if email, err := s.TakeEmail(t.Context()); err == nil {
		t.Errorf("%+v waits", email)
	}
}

type brokenAlerts struct{ fakeStore }

func (brokenAlerts) Alerts(context.Context, string) (store.Alerts, error) {
	return store.Alerts{}, errBroken
}

func (brokenAlerts) PutAlerts(context.Context, store.Alerts, *store.Email) error { return errBroken }

func TestAlertsWithoutDatabase(t *testing.T) {
	c := client{t: t, handler: handler(t, brokenAlerts{}, nil)}
	c.do("GET", "/v1/alerts", "", http.StatusInternalServerError)
	c.do("PUT", "/v1/alerts", `{"addresses":[]}`, http.StatusInternalServerError)
}
