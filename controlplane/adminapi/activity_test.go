package adminapi_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

func report(cluster string, age time.Duration, content string) store.Report {
	return store.Report{Cluster: cluster, LastSeenAt: now.Add(-age), Content: json.RawMessage(content)}
}

func getActivity(t *testing.T, s fakeStore) (services, consumers map[string]map[string]any) {
	t.Helper()
	c := client{t: t, handler: handler(t, s, func() time.Time { return now })}
	document := c.do("GET", "/v1/activity", "", http.StatusOK)
	byName := func(items any) map[string]map[string]any {
		found := map[string]map[string]any{}
		for _, item := range items.([]any) {
			entry := item.(map[string]any)
			found[entry["workspace"].(string)+"/"+entry["name"].(string)] = entry
		}
		return found
	}
	return byName(document["services"]), byName(document["consumers"])
}

func TestSilenceFollowsTheReportPeriod(t *testing.T) {
	const content = `{"services":[{"workspace":"shop","name":"orders","requests":1}]}`
	for _, test := range []struct {
		period, silence time.Duration
		offline         bool
	}{
		{time.Second, 29 * time.Second, false},
		{time.Second, 31 * time.Second, true},
		{time.Minute, 179 * time.Second, false},
		{time.Minute, 181 * time.Second, true},
	} {
		latest := report("", test.silence, content)
		latest.ReportPeriod = test.period
		s := fakeStore{activities: []store.Report{latest}, nodes: []store.DataPlane{{
			Name: "node", SnapshotVersion: 5, Status: []byte("{}"), LastSeenAt: now.Add(-test.silence), ReportPeriod: test.period,
		}}}
		services, _ := getActivity(t, s)
		if (len(services) == 0) != test.offline {
			t.Errorf("%+v: got the services %v", test, services)
		}
		c := client{t: t, handler: handler(t, s, func() time.Time { return now })}
		node := c.do("GET", "/v1/data-planes", "", http.StatusOK)["items"].([]any)[0].(map[string]any)
		if (node["state"] == "offline") != test.offline || node["report_period"] != test.period.Seconds() {
			t.Errorf("%+v: got %v", test, node)
		}
	}
}

func TestServiceStates(t *testing.T) {
	services, _ := getActivity(t, fakeStore{activities: []store.Report{
		report("", time.Second, `{"services":[
			{"workspace":"shop","name":"fine","requests":10,"errors":0},
			{"workspace":"shop","name":"flaky","requests":10,"errors":1,"last_error_status":500},
			{"workspace":"shop","name":"broken","requests":2,"errors":2,"last_error_status":502},
			{"workspace":"shop","name":"idle","requests":0,"errors":0,"targets":2,"unhealthy_targets":0},
			{"workspace":"shop","name":"weakened","requests":0,"errors":0,"targets":2,"unhealthy_targets":1},
			{"workspace":"shop","name":"down","requests":0,"errors":0,"targets":2,"unhealthy_targets":2}]}`),
		report("", time.Second, `{"services":[
			{"workspace":"shop","name":"broken","requests":1,"errors":0},
			{"workspace":"shop","name":"flaky","requests":5,"errors":1,"last_error_status":504},
			{"workspace":"shop","name":"idle","requests":0,"errors":0,"targets":2,"unhealthy_targets":1}]}`),
		report("", time.Minute, `{"services":[{"workspace":"shop","name":"gone","requests":1,"errors":0}]}`),
		report("", time.Second, `{"services":"unreadable"}`),
	}})
	for name, want := range map[string]string{
		"fine": "ok", "flaky": "degraded", "broken": "error", "idle": "degraded", "weakened": "degraded", "down": "error",
	} {
		if got := services["shop/"+name]["state"]; got != want {
			t.Errorf("%s is %v, want %s", name, got, want)
		}
	}
	if len(services) != 6 {
		t.Errorf("a silent gateway still speaks: %v", services)
	}
	if got := services["shop/flaky"]; got["requests"] != 15.0 || got["errors"] != 2.0 || got["last_error_status"] != 504.0 {
		t.Errorf("the reports are not joined: %v", got)
	}
}

func TestActiveConsumers(t *testing.T) {
	_, consumers := getActivity(t, fakeStore{activities: []store.Report{
		report("", time.Second, `{"consumers":[
			{"workspace":"shop","name":"mobile","service":"stock","last_seen_at":1767225500},
			{"workspace":"shop","name":"mobile","service":"orders","last_seen_at":1767225590}]}`),
		report("", time.Second, `{"consumers":[{"workspace":"shop","name":"mobile","service":"orders","last_seen_at":1767225580}]}`),
	}})
	mobile := consumers["shop/mobile"]
	used, _ := json.Marshal(mobile["services"])
	if string(used) != `["orders","stock"]` || mobile["last_seen_at"] != "2025-12-31T23:59:50Z" {
		t.Errorf("%v", mobile)
	}
}

// A stolen gateway must not lie about the workspaces of the others.
func TestClustersSpeakForTheirWorkspaces(t *testing.T) {
	const content = `{"services":[{"workspace":"shop","name":"a","requests":1,"errors":0},{"workspace":"bank","name":"b","requests":1,"errors":1}],
		"consumers":[{"workspace":"bank","name":"c","service":"b","last_seen_at":1}]}`
	services, consumers := getActivity(t, fakeStore{
		clusters:   []store.Cluster{{Name: "shop", SnapshotCluster: config.SnapshotCluster{Workspaces: []string{"shop"}}}},
		activities: []store.Report{report("shop", time.Second, content), report("unknown", time.Second, content)},
	})
	if len(services) != 1 || services["shop/a"]["requests"] != 1.0 || len(consumers) != 0 {
		t.Errorf("%v, %v", services, consumers)
	}
}

func TestActivityOfReadableWorkspaces(t *testing.T) {
	admin, s := newClient(t)
	for _, name := range []string{"shop", "bank"} {
		admin.do("POST", "/v1/workspaces", `{"name":"`+name+`"}`, http.StatusCreated)
	}
	status := `{"activity":{"services":[{"workspace":"shop","name":"a","requests":1,"errors":0},{"workspace":"bank","name":"b","requests":1,"errors":0}]}}`
	if err := s.SaveDataPlane(t.Context(), store.DataPlane{Name: "node", Status: json.RawMessage(status)}); err != nil {
		t.Fatal(err)
	}
	viewer := admin.signIn("ada", `"roles":{"shop":"viewer"}`)
	for want, c := range map[int]client{2: admin, 1: viewer} {
		if got := c.do("GET", "/v1/activity", "", http.StatusOK)["services"].([]any); len(got) != want {
			t.Errorf("got %v, want %d services", got, want)
		}
	}
}

func TestActivityWithoutDatabase(t *testing.T) {
	broken := errors.New("broken")
	for _, s := range []fakeStore{{activitiesError: broken}, {clustersError: broken}} {
		client{t: t, handler: handler(t, s, nil)}.do("GET", "/v1/activity", "", http.StatusInternalServerError)
	}
}

func TestMissingSecrets(t *testing.T) {
	c := client{t: t, handler: handler(t, fakeStore{activities: []store.Report{
		report("", time.Second, `{"missing_secrets":[{"workspace":"shop","name":"openai"},{"workspace":"shop","name":"mistral"}]}`),
		report("", time.Second, `{"missing_secrets":[{"workspace":"shop","name":"openai"}]}`),
		report("pay", time.Second, `{"missing_secrets":[{"workspace":"shop","name":"foreign"}]}`),
	}}, func() time.Time { return now })}
	var names []string
	for _, item := range c.do("GET", "/v1/activity", "", http.StatusOK)["missing_secrets"].([]any) {
		names = append(names, item.(map[string]any)["name"].(string))
	}
	if len(names) != 2 || names[0] != "mistral" || names[1] != "openai" {
		t.Errorf("got %v", names)
	}
}
