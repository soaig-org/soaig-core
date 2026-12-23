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

func used(consumer string, tokens string, shared bool, lastUsedAt int64) string {
	return fmt.Sprintf(`{"workspace":"shop","consumer":%q,"plugin_id":"p1","window":"day","limit":100,"used":%s,"shared":%t,"resets_at":%d,"last_used_at":%d}`,
		consumer, tokens, shared, now.Add(time.Hour).Unix(), now.Unix()+lastUsedAt)
}

func getBudgets(t *testing.T, s fakeStore, query string) string {
	t.Helper()
	c := client{t: t, handler: handler(t, s, func() time.Time { return now })}
	var lines []string
	for _, item := range c.do("GET", "/v1/token-budgets"+query, "", http.StatusOK)["items"].([]any) {
		b := item.(map[string]any)
		lines = append(lines, fmt.Sprintf("%v/%v %v used %v left %v shared %v at %v",
			b["workspace"], b["consumer"], b["window"], b["used"], b["remaining"], b["shared"], b["last_used_at"]))
	}
	return strings.Join(lines, "\n")
}

func TestTokenBudgetsAreJoined(t *testing.T) {
	const at = "at 2025-12-31T23:59:5"
	for name, test := range map[string]struct {
		reports []store.Report
		want    string
	}{
		"gateways that count alone": {
			[]store.Report{report("", 0, "["+used("ann", "70", false, -5)+"]"), report("", 0, "["+used("ann", "50", false, -8)+"]")},
			"shop/ann day used 120 left 0 shared false " + at + "5Z",
		},
		"gateways that share a count": {
			// The oldest total still holds the estimate of a call that is over.
			[]store.Report{
				report("", 0, "["+used("ann", "90", true, -9)+"]"), report("", 0, "["+used("ann", "40", true, -5)+"]"),
				report("", 0, "["+used("ann", "10", true, -8)+"]"),
			},
			"shop/ann day used 40 left 60 shared true " + at + "5Z",
		},
		"clusters with a Redis each": {
			[]store.Report{report("a", 0, "["+used("ann", "30", true, -9)+"]"), report("b", 0, "["+used("ann", "40", true, -5)+"]")},
			"shop/ann day used 70 left 30 shared true " + at + "5Z",
		},
		"silent, unreadable and past": {
			[]store.Report{
				report("", time.Minute, "["+used("ann", "30", true, -9)+"]"), report("", 0, `{"not":"a list"}`),
				report("", 0, `[{"workspace":"shop","consumer":"ann","window":"day","limit":1,"used":1,"resets_at":1,"last_used_at":1}]`),
			},
			"",
		},
	} {
		t.Run(name, func(t *testing.T) {
			clusters := []store.Cluster{}
			for _, cluster := range []string{"a", "b"} {
				clusters = append(clusters, store.Cluster{Name: cluster, SnapshotCluster: config.SnapshotCluster{Workspaces: []string{"shop"}}})
			}
			if got := getBudgets(t, fakeStore{budgets: test.reports, clusters: clusters}, ""); got != test.want {
				t.Errorf("got  %s\nwant %s", got, test.want)
			}
		})
	}
}

func TestTokenBudgetsAreFiltered(t *testing.T) {
	// Lua writes large numbers with an exponent.
	s := fakeStore{budgets: []store.Report{report("", 0, "["+used("bob", "1e+15", true, 0)+","+used("ann", "1", true, 0)+"]")}}
	for query, want := range map[string]string{
		"": "ann,bob", "?consumer=bob": "bob", "?workspace=shop&consumer=ann": "ann", "?workspace=bank": "",
	} {
		var found []string
		for line := range strings.Lines(getBudgets(t, s, query)) {
			found = append(found, strings.TrimPrefix(strings.Fields(line)[0], "shop/"))
		}
		if got := strings.Join(found, ","); got != want {
			t.Errorf("%s: got %s, want %s", query, got, want)
		}
	}
	// A cluster only speaks for the workspaces that it serves.
	s = fakeStore{budgets: []store.Report{report("stolen", 0, "["+used("ann", "1", true, 0)+"]")}, clusters: []store.Cluster{{Name: "stolen"}}}
	if got := getBudgets(t, s, ""); got != "" {
		t.Errorf("got %s", got)
	}
}

func TestTokenBudgetsWithoutDatabase(t *testing.T) {
	client{t: t, handler: handler(t, fakeStore{budgetsError: errors.New("broken")}, nil)}.do("GET", "/v1/token-budgets", "", http.StatusInternalServerError)
}
