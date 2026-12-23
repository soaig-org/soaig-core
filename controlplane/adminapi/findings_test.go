package adminapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

func getFindings(t *testing.T, s fakeStore) map[string][]any {
	t.Helper()
	c := client{t: t, handler: handler(t, s, func() time.Time { return now.Add(10 * time.Minute) })}
	for i := range s.findings {
		s.findings[i].LastSeenAt = s.findings[i].LastSeenAt.Add(10 * time.Minute)
	}
	document := c.do("GET", "/v1/findings", "", http.StatusOK)
	if document["since"] != "2025-12-31T01:00:00Z" {
		t.Errorf("since %v", document["since"])
	}
	found := map[string][]any{}
	for _, name := range []string{"counts", "countries", "rules", "requests"} {
		found[name] = document[name].([]any)
	}
	return found
}

func suspicious(route string, at int) string {
	return fmt.Sprintf(`{"workspace":"shop","route":%q,"plugin_id":"p1","at":%d,"request_id":"r%d","method":"GET","path":"/a","client":"192.0.2.1",
		"finding":"attack","refused":true,"score":5,"rules":[{"id":942100,"message":"SQL","fields":["ARGS:a"]}]}`, route, at, at)
}

func TestFindingsAreJoined(t *testing.T) {
	const (
		first = `{"counts":[
				{"workspace":"shop","route":"b","at":1767222000,"finding":"attack","refused":true,"requests":2},
				{"workspace":"shop","route":"b","at":1767222000,"finding":"attack","refused":false,"requests":7},
				{"workspace":"shop","route":"a","at":1767218400,"finding":"failed","refused":false,"requests":1}],
			"countries":[
				{"workspace":"shop","route":"b","country":"FR","finding":"attack","refused":true,"requests":2},
				{"workspace":"shop","route":"b","country":"BR","finding":"attack","refused":true,"requests":4}],
			"rules":[
				{"workspace":"shop","route":"b","plugin_id":"p1","id":942100,"message":"SQL","field":"ARGS:old","requests":2,"last_seen_at":1767222001},
				{"workspace":"shop","route":"b","plugin_id":"p1","name":"coupon","requests":4,"last_seen_at":1767222001}]}`
		second = `{"counts":[{"workspace":"shop","route":"b","at":1767222000,"finding":"attack","refused":true,"requests":3}],
			"countries":[{"workspace":"shop","route":"b","country":"FR","finding":"attack","refused":true,"requests":3}],
			"rules":[{"workspace":"shop","route":"b","plugin_id":"p1","id":942100,"message":"SQL","field":"ARGS:new","requests":3,"last_seen_at":1767222002}]}`
	)
	found := getFindings(t, fakeStore{findings: []store.Report{
		report("", time.Second, first), report("", time.Second, second),
		report("", time.Minute, first), report("", time.Second, `{"counts":"unreadable"}`),
	}})
	got, _ := json.Marshal(found)
	want := `{"countries":[` +
		`{"country":"FR","finding":"attack","refused":true,"requests":5,"route":"b","workspace":"shop"},` +
		`{"country":"BR","finding":"attack","refused":true,"requests":4,"route":"b","workspace":"shop"}],` +
		`"counts":[` +
		`{"at":"2025-12-31T22:00:00Z","finding":"failed","refused":false,"requests":1,"route":"a","workspace":"shop"},` +
		`{"at":"2025-12-31T23:00:00Z","finding":"attack","refused":false,"requests":7,"route":"b","workspace":"shop"},` +
		`{"at":"2025-12-31T23:00:00Z","finding":"attack","refused":true,"requests":5,"route":"b","workspace":"shop"}],` +
		`"requests":[],"rules":[` +
		`{"field":"ARGS:new","id":942100,"last_seen_at":"2025-12-31T23:00:02Z","message":"SQL","plugin_id":"p1","requests":5,"route":"b","workspace":"shop"},` +
		`{"last_seen_at":"2025-12-31T23:00:01Z","name":"coupon","plugin_id":"p1","requests":4,"route":"b","workspace":"shop"}]}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// Many gateways do not make the answer grow, and a scan of one route does not
// hide the requests of the others.
func TestLatestSuspiciousRequests(t *testing.T) {
	requests := []string{suspicious("quiet", 1)}
	for at := range 30 {
		requests = append(requests, suspicious("scanned", 100+at))
	}
	content := `{"requests":[` + strings.Join(requests, ",") + `]}`
	got := getFindings(t, fakeStore{findings: []store.Report{report("", time.Second, content)}})["requests"]
	if len(got) != 21 || got[0].(map[string]any)["request_id"] != "r129" || got[20].(map[string]any)["route"] != "quiet" {
		t.Errorf("%d requests: %v", len(got), got)
	}
}

func TestFindingsOfReadableWorkspaces(t *testing.T) {
	const content = `{"counts":[{"workspace":"bank","route":"a","at":1,"finding":"attack","refused":true,"requests":1}],
		"countries":[{"workspace":"bank","route":"a","country":"FR","finding":"attack","refused":true,"requests":1}],
		"rules":[{"workspace":"bank","route":"a","plugin_id":"p","id":1,"requests":1,"last_seen_at":1}],
		"requests":[{"workspace":"bank","route":"a"}]}`
	found := getFindings(t, fakeStore{
		clusters: []store.Cluster{{Name: "shop", SnapshotCluster: config.SnapshotCluster{Workspaces: []string{"shop"}}}},
		findings: []store.Report{report("shop", time.Second, content)},
	})
	for name, items := range found {
		if len(items) != 0 {
			t.Errorf("a cluster speaks for a workspace that it does not serve: %s %v", name, items)
		}
	}
}

func TestFindingsWithoutDatabase(t *testing.T) {
	client{t: t, handler: handler(t, fakeStore{findingsError: errors.New("broken")}, nil)}.do("GET", "/v1/findings", "", http.StatusInternalServerError)
}
