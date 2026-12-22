package adminapi_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

func TestClusters(t *testing.T) {
	admin, s := newClient(t)
	for _, name := range []string{"payments", "orders"} {
		admin.do("POST", "/v1/workspaces", fmt.Sprintf(`{"name":%q}`, name), http.StatusCreated)
	}
	viewer := admin.signIn("ada", `"roles":{"payments":"viewer"}`)
	const path = "/v1/clusters/shared"
	const document = `{"name":"shared","workspaces":["payments","orders"],"service_accounts":["shared:gateway"]}`
	saved := admin.do("PUT", path, document, http.StatusOK)
	if saved["name"] != "shared" || len(saved["workspaces"].([]any)) != 2 || saved["data_planes"] != float64(0) {
		t.Errorf("%v", saved)
	}
	admin.do("PUT", "/v1/clusters/orders", `{"workspaces":["orders"]}`, http.StatusOK)
	if got := admin.do("GET", "/v1/audit?kind=cluster", "", http.StatusOK)["items"].([]any); len(got) != 2 {
		t.Errorf("audit: %v", got)
	}
	viewer.do("PUT", path, document, http.StatusForbidden)
	viewer.do("DELETE", path, "", http.StatusForbidden)

	seen := viewer.do("GET", path, "", http.StatusOK)
	if got := seen["workspaces"].([]any); len(got) != 1 || got[0] != "payments" || seen["service_accounts"] != nil {
		t.Errorf("a viewer sees %v", seen)
	}
	viewer.do("GET", "/v1/clusters/orders", "", http.StatusNotFound)
	admin.do("GET", "/v1/clusters/none", "", http.StatusNotFound)
	if got := names(admin.do("GET", "/v1/clusters", "", http.StatusOK)); !slices.Equal(got, []string{"orders", "shared"}) {
		t.Errorf("got %v", got)
	}
	if got := names(viewer.do("GET", "/v1/clusters", "", http.StatusOK)); !slices.Equal(got, []string{"shared"}) {
		t.Errorf("got %v", got)
	}

	for name, cluster := range map[string]string{"node": "", "orders.1": "orders", "shared.1": "shared"} {
		if err := s.SaveDataPlane(t.Context(), store.DataPlane{Name: name, Cluster: cluster}); err != nil {
			t.Fatal(err)
		}
	}
	for query, want := range map[string][]string{"": {"node", "orders.1", "shared.1"}, "?cluster=shared": {"shared.1"}, "?cluster=none": nil} {
		if got := names(admin.do("GET", "/v1/data-planes"+query, "", http.StatusOK)); !slices.Equal(got, want) {
			t.Errorf("%q: got %v", query, got)
		}
	}
	if got := names(viewer.do("GET", "/v1/data-planes", "", http.StatusOK)); !slices.Equal(got, []string{"node", "shared.1"}) {
		t.Errorf("a viewer sees %v", got)
	}
	if got := viewer.scrape().Body.String(); !strings.Contains(got, `cluster="shared"`) || strings.Contains(got, "orders") {
		t.Errorf("the metrics of a viewer show %s", got)
	}
	admin.do("DELETE", path, "", http.StatusConflict)
	admin.do("DELETE", "/v1/clusters/none", "", http.StatusNotFound)
	admin.do("PUT", "/v1/clusters/empty", `{"workspaces":[]}`, http.StatusOK)
	admin.do("DELETE", "/v1/clusters/empty", "", http.StatusNoContent)
}

func TestInvalidClusters(t *testing.T) {
	c, s := newClient(t)
	for path, body := range map[string]string{
		"/v1/clusters/a%20b": `{"workspaces":[]}`,
		"/v1/clusters/a":     `{"name":"b","workspaces":[]}`,
		"/v1/clusters/b":     `{}`,
		"/v1/clusters/c":     `{`,
		"/v1/clusters/d":     `{"workspaces":["none"]}`,
		"/v1/clusters/e":     `{"workspaces":[],"service_accounts":["gateway"]}`,
	} {
		c.do("PUT", path, body, http.StatusUnprocessableEntity)
	}
	s.Close()
	c.do("GET", "/v1/clusters", "", http.StatusInternalServerError)
	c.do("PUT", "/v1/clusters/a", `{"workspaces":["default"]}`, http.StatusInternalServerError)
	c.do("PUT", "/v1/clusters/a", `{"workspaces":[]}`, http.StatusInternalServerError)
}
