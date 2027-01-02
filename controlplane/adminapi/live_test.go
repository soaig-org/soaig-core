package adminapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

const captured = `{"requests":[
	{"started_at":1767225601.5,"duration":0.012,"request_id":"2","client":"192.0.2.1","method":"GET","host":"api.test","path":"/orders","status":200,
		"workspace":"default","service":"sales","route":"orders","consumer":"ann","country":"FR"},
	{"started_at":1767225600,"duration":0.5,"request_id":"1","client":"192.0.2.1","method":"GET","host":"api.test","path":"/returns","status":502,
		"workspace":"default","service":"sales","route":"returns"},
	{"started_at":1767225602,"request_id":"3","path":"/accounts","status":200,"workspace":"bank","service":"accounts","route":"accounts"},
	{"started_at":1767225603,"request_id":"4","path":"/none","status":404}],"skipped":{%s}}`

// live returns the identifiers of the requests, and how many are missing.
func (c client) live(filter string, after int64) string {
	c.t.Helper()
	page := c.do("GET", fmt.Sprintf("/v1/traffic/requests?%s&after=%d", filter, after), "", http.StatusOK)
	var ids []string
	for _, item := range page["items"].([]any) {
		ids = append(ids, item.(map[string]any)["request_id"].(string))
	}
	return fmt.Sprintf("%s skipped %v", strings.Join(ids, " "), page["skipped"])
}

func TestLiveRequests(t *testing.T) {
	c, s := newClient(t)
	ctx := t.Context()
	c.do("POST", "/v1/workspaces", `{"name":"bank"}`, http.StatusCreated)
	if _, err := s.PutCluster(ctx, "eu", config.SnapshotCluster{Workspaces: []string{"bank"}}); err != nil {
		t.Fatal(err)
	}
	ada := c.signIn("ada", `"roles":{"default":"viewer"}`)
	nobody := c.signIn("nobody", `"roles":{}`)

	first := c.do("GET", "/v1/traffic/requests", "", http.StatusOK)
	if len(first["items"].([]any)) != 0 || first["next"] != 0.0 {
		t.Errorf("%v", first)
	}
	watches, err := s.Watches(ctx)
	if err != nil || len(watches) != 1 || watches[0].Workspaces != nil {
		t.Fatalf("%+v, %v", watches, err)
	}
	add := func(cluster, content string) {
		t.Helper()
		if err := s.AddLiveRequests(ctx, store.LiveBatch{Gateway: "g", Cluster: cluster, Content: []byte(content)}); err != nil {
			t.Fatal(err)
		}
	}
	add("", fmt.Sprintf(captured, `"`+watches[0].ID+`":7`))
	add("", "broken")

	for filter, want := range map[string]string{
		"":                                       "1 2 3 4 skipped 7",
		"workspace=default":                      "1 2 skipped 0",
		"workspace=default&service=sales":        "1 2 skipped 0",
		"workspace=default&service=other":        " skipped 0",
		"workspace=default&route=orders":         "2 skipped 0",
		"workspace=bank&service=accounts&after=": "3 skipped 0",
		"cluster=eu":                             " skipped 0",
	} {
		if got := c.live(strings.TrimSuffix(filter, "&after="), 0); got != want {
			t.Errorf("%s: got %q, want %q", filter, got, want)
		}
	}
	// Each one sees what they may read, and the requests without route are for the administrators.
	if got := ada.live("", 0); got != "1 2 skipped 0" {
		t.Errorf("got %q", got)
	}
	if got := nobody.live("", 0); got != " skipped 0" {
		t.Errorf("got %q", got)
	}
	ada.do("GET", "/v1/traffic/requests?workspace=bank", "", http.StatusNotFound)
	// What a gateway captures for them stops at their workspaces too.
	watches, _ = s.Watches(ctx)
	if !slices.ContainsFunc(watches, func(w store.Watch) bool { return len(w.Workspaces) == 1 && w.Workspaces["default"] && w.Service == "" }) {
		t.Errorf("%+v", watches)
	}

	item := c.do("GET", "/v1/traffic/requests?workspace=default&route=orders&after=0", "", http.StatusOK)["items"].([]any)[0].(map[string]any)
	if item["at"] != "2026-01-01T00:00:01.5Z" || item["duration_ms"] != 12.0 || item["gateway"] != "g" || item["consumer"] != "ann" || item["country"] != "FR" {
		t.Errorf("%v", item)
	}

	// A cluster only speaks for the workspaces that it serves.
	last := int64(c.do("GET", "/v1/traffic/requests", "", http.StatusOK)["next"].(float64))
	add("eu", fmt.Sprintf(captured, ""))
	if got := c.live("cluster=eu", last); got != "3 4 skipped 0" {
		t.Errorf("got %q", got)
	}
}

func TestManyLiveRequestsAreCut(t *testing.T) {
	s := fakeStore{live: []store.LiveBatch{{ID: 9, Content: []byte(`{"requests":[{}` + strings.Repeat(",{}", 209) + `]}`)}}}
	page := client{t: t, handler: handler(t, s, nil)}.do("GET", "/v1/traffic/requests?after=3", "", http.StatusOK)
	if len(page["items"].([]any)) != 200 || page["skipped"] != 10.0 || page["next"] != 9.0 {
		t.Errorf("%d requests, skipped %v, next %v", len(page["items"].([]any)), page["skipped"], page["next"])
	}
}

func TestWrongLiveRequests(t *testing.T) {
	c := client{t: t, handler: handler(t, fakeStore{}, nil)}
	for _, query := range []string{"workspace=a%20b", "service=s", "route=r", "after=x", "after=-1"} {
		c.do("GET", "/v1/traffic/requests?"+query, "", http.StatusBadRequest)
	}
	lost := errors.New("broken")
	for _, test := range []struct {
		store fakeStore
		query string
	}{
		{fakeStore{watchError: lost}, ""},
		{fakeStore{lastLiveError: lost}, ""},
		{fakeStore{liveError: lost}, "?after=0"},
		{fakeStore{clustersError: lost}, "?after=0"},
	} {
		client{t: t, handler: handler(t, test.store, nil)}.do("GET", "/v1/traffic/requests"+test.query, "", http.StatusInternalServerError)
	}
	reader := readerStore{fakeStore{workspacesError: lost}}
	client{t: t, handler: handler(t, reader, nil), bearer: "ada"}.do("GET", "/v1/traffic/requests", "", http.StatusInternalServerError)
}

// readerStore accepts any token, for somebody who reads one workspace.
type readerStore struct{ fakeStore }

func (readerStore) Authenticate(context.Context, string, time.Duration) (store.Caller, error) {
	return store.Caller{Name: "ada", Rights: store.Rights{Roles: map[string]store.Role{"shop": store.RoleViewer}}}, nil
}
