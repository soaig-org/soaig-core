package adminapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

func TestCountriesAreJoined(t *testing.T) {
	const content = `[{"workspace":"shop","country":"US","requests":2},{"workspace":"shop","country":"FR","requests":3},
		{"workspace":"bank","cluster":"","country":"FR","requests":5}]`
	s := fakeStore{
		clusters: []store.Cluster{{Name: "eu", SnapshotCluster: config.SnapshotCluster{Workspaces: []string{"shop"}}}},
		countries: []store.Report{
			report("", time.Second, content), report("", time.Second, content), report("", time.Minute, content),
			// A cluster only speaks for the workspaces that it serves.
			report("eu", time.Second, content), report("stolen", time.Second, content),
			report("", time.Second, `{"not":"a list"}`),
		},
	}
	c := client{t: t, handler: handler(t, s, func() time.Time { return now })}
	var got []string
	for _, item := range c.do("GET", "/v1/traffic/countries", "", http.StatusOK)["items"].([]any) {
		traffic := item.(map[string]any)
		cluster, _ := traffic["cluster"].(string)
		got = append(got, fmt.Sprintf("%v/%s %v %v", traffic["workspace"], cluster, traffic["country"], traffic["requests"]))
	}
	if want := "bank/ FR 10, shop/ FR 6, shop/ US 4, shop/eu FR 3, shop/eu US 2"; strings.Join(got, ", ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, ", "), want)
	}
}

func TestCountriesWithoutDatabase(t *testing.T) {
	client{t: t, handler: handler(t, fakeStore{countriesError: errors.New("broken")}, nil)}.do("GET", "/v1/traffic/countries", "", http.StatusInternalServerError)
}
