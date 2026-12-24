package store_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

var thisMonth = time.Now().UTC().Format("2006-01")

func counted(month, workspace, consumer, price string, calls int) string {
	return fmt.Sprintf(`{"month":%q,"workspace":%q,"service":"orders","route":"read","consumer":%q,"price":%s,"currency":"EUR","calls":%d}`,
		month, workspace, consumer, price, calls)
}

func saveCosts(t *testing.T, s *store.Store, gateway, run string, sequence uint64, items ...string) {
	t.Helper()
	err := s.SaveCosts(t.Context(), store.CostReport{
		Gateway: gateway, Run: run, Sequence: sequence, Items: json.RawMessage("[" + strings.Join(items, ",") + "]"),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func costs(t *testing.T, s *store.Store, month, workspace string) string {
	t.Helper()
	found, err := s.Costs(t.Context(), month, workspace)
	if err != nil {
		t.Fatal(err)
	}
	lines := make([]string, 0, len(found))
	for _, c := range found {
		lines = append(lines, fmt.Sprintf("%s/%s %d x %s = %s", c.Workspace, c.Consumer, c.Calls, c.Price, c.Cost))
	}
	return strings.Join(lines, ", ")
}

func TestCostsAddWhatIsNew(t *testing.T) {
	s := open(t, testdb.New(t))
	ann := func(calls int) string { return counted(thisMonth, "default", "ann", "1e-05", calls) }
	saveCosts(t, s, "a", "r1", 1, ann(10))
	saveCosts(t, s, "a", "r1", 1, ann(10)) // sent twice
	saveCosts(t, s, "a", "r1", 3, ann(15), counted(thisMonth, "default", "", "0.002", 2))
	saveCosts(t, s, "a", "r1", 2, ann(12)) // late
	saveCosts(t, s, "b", "r1", 1, ann(100))
	saveCosts(t, s, "a", "r2", 1, ann(1000)) // after a restart
	const want = "default/ 2 x 0.002 = 0.004, default/ann 1115 x 0.00001 = 0.01115"
	if got := costs(t, s, thisMonth, ""); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestCostsAreFiltered(t *testing.T) {
	s := open(t, testdb.New(t))
	if _, err := s.CreateWorkspace(t.Context(), "shop", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	last := time.Now().UTC().AddDate(0, 0, -time.Now().UTC().Day()).Format("2006-01")
	saveCosts(t, s, "a", "r1", 1, counted(thisMonth, "default", "ann", "1", 1), counted(thisMonth, "shop", "ann", "1", 2),
		counted(last, "shop", "ann", "1", 3), counted("2020-01", "shop", "ann", "1", 4), counted(thisMonth, "gone", "ann", "1", 5))
	for _, test := range []struct{ month, workspace, want string }{
		{thisMonth, "", "default/ann 1 x 1 = 1, shop/ann 2 x 1 = 2"},
		{thisMonth, "shop", "shop/ann 2 x 1 = 2"},
		{last, "", "shop/ann 3 x 1 = 3"},
		{"2020-01", "", ""},
	} {
		if got := costs(t, s, test.month, test.workspace); got != test.want {
			t.Errorf("%s %s: got %s", test.month, test.workspace, got)
		}
	}
	months, err := s.CostMonths(t.Context())
	want := []store.CostMonth{{Month: thisMonth, Workspace: "default"}, {Month: thisMonth, Workspace: "shop"}, {Month: last, Workspace: "shop"}}
	if err != nil || fmt.Sprint(months) != fmt.Sprint(want) {
		t.Errorf("got %v, %v", months, err)
	}
	if err := s.DeleteWorkspace(t.Context(), "shop"); err != nil {
		t.Fatal(err)
	}
	if got := costs(t, s, thisMonth, ""); got != "default/ann 1 x 1 = 1" {
		t.Errorf("after the deletion: got %s", got)
	}
}

// A cluster only speaks for the workspaces that it serves.
func TestCostsOfAClusterStayInItsWorkspaces(t *testing.T) {
	s := open(t, testdb.New(t))
	for _, name := range []string{"shop", "bank"} {
		if _, err := s.CreateWorkspace(t.Context(), name, store.Settings{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PutCluster(t.Context(), "payments", config.SnapshotCluster{Workspaces: []string{"bank"}}); err != nil {
		t.Fatal(err)
	}
	err := s.SaveCosts(t.Context(), store.CostReport{
		Gateway: "payments.a1", Cluster: "payments", Run: "r", Sequence: 1,
		Items: json.RawMessage("[" + counted(thisMonth, "shop", "ann", "1", 1) + "," + counted(thisMonth, "bank", "ann", "1", 1) + "]"),
	})
	if got := costs(t, s, thisMonth, ""); err != nil || got != "bank/ann 1 x 1 = 1" {
		t.Errorf("got %s, %v", got, err)
	}
}

// What cannot be added is not marked as known.
func TestCostsAreAtomic(t *testing.T) {
	for name, statement := range map[string]string{
		"adding":    "ALTER TABLE costs ADD CHECK (calls < 5)",
		"marking":   "ALTER TABLE cost_reports ADD CHECK (sequence < 1)",
		"reporting": "ALTER TABLE cost_reports ADD CHECK (run <> 'r1')",
	} {
		url := testdb.New(t)
		s := open(t, url)
		execute(t, url, statement)
		report := store.CostReport{Gateway: "a", Run: "r1", Sequence: 1, Items: json.RawMessage("[" + counted(thisMonth, "default", "ann", "1", 9) + "]")}
		if err := s.SaveCosts(t.Context(), report); err == nil {
			t.Errorf("%s: no error", name)
		}
		if got := costs(t, s, thisMonth, ""); got != "" {
			t.Errorf("%s: got %s", name, got)
		}
	}
}

// A gateway that comes back after the cleanup must not count twice.
func TestForgottenReportsAreNotCountedAgain(t *testing.T) {
	url := testdb.New(t)
	s := open(t, url)
	saveCosts(t, s, "a", "old", 1, counted(thisMonth, "default", "ann", "1", 1))
	saveCosts(t, s, "a", "recent", 1, counted(thisMonth, "default", "ann", "1", 1))
	execute(t, url, "UPDATE cost_reports SET reported_at = now() - interval '71 days' WHERE run = 'old'")
	if err := s.ForgetCostReports(t.Context()); err != nil {
		t.Fatal(err)
	}
	execute(t, url, "DO $$ BEGIN ASSERT (SELECT array_agg(run) FROM cost_reports) = '{recent}'; END $$")
	longAgo := time.Now().UTC().AddDate(0, 0, -71).Format("2006-01")
	saveCosts(t, s, "a", "old", 2, counted(longAgo, "default", "ann", "1", 2))
	if got := costs(t, s, longAgo, ""); got != "" {
		t.Errorf("got %s", got)
	}
}

// A budget counts every call of its scope, whatever its price came from.
func TestCostBudgets(t *testing.T) {
	s := open(t, testdb.New(t))
	if _, err := s.CreateWorkspace(t.Context(), "shop", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	const plugins = `
format: soaig/v1
workspace: shop
services: [{name: orders, host: a.b}, {name: other, host: a.b}]
routes: [{name: read, service: orders, paths: [/read]}]
consumers: [{name: ann}]
plugins:
  - {name: a-all, plugin: pricing, config: {price: 1, budget: 0.50, over_budget: block}}
  - {name: b-other, plugin: pricing, service: other, config: {price: 1, budget: 5}}
  - {name: c-route, plugin: pricing, route: read, config: {price: 1, budget: 5, alert_at: 0.5}}
  - {name: d-ann, plugin: pricing, service: orders, consumer: ann, config: {price: 1, budget: 5}}
  - {name: e-dollars, plugin: pricing, route: read, consumer: ann, config: {price: 1, budget: 5, currency: USD}}
  - {name: f-off, plugin: pricing, consumer: ann, enabled: false, config: {price: 1, budget: 5}}
  - {name: g-price, plugin: pricing, service: other, consumer: ann, config: {price: 1}}
`
	declaration, err := catalog(t).ParseFile([]byte(plugins))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(t.Context(), declaration, false); err != nil {
		t.Fatal(err)
	}
	saveCosts(t, s, "a", "r1", 1, counted(thisMonth, "shop", "ann", "0.1", 3), counted(thisMonth, "shop", "", "2", 1),
		counted("2020-01", "shop", "ann", "9", 9), counted(thisMonth, "default", "ann", "9", 9))
	if _, err := s.PutCluster(t.Context(), "payments", config.SnapshotCluster{Workspaces: []string{"default"}}); err != nil {
		t.Fatal(err)
	}
	for cluster, want := range map[string]string{
		"":         "a-all 2.3/0.5 EUR 0.8 block, b-other 0/5 EUR 0.8 alert, c-route 2.3/5 EUR 0.5 alert, d-ann 0.3/5 EUR 0.8 alert, e-dollars 0/5 USD 0.8 alert",
		"payments": "",
	} {
		budgets, err := s.CostBudgets(t.Context(), thisMonth, cluster)
		if err != nil {
			t.Fatal(err)
		}
		lines := make([]string, 0, len(budgets))
		for _, b := range budgets {
			lines = append(lines, fmt.Sprintf("%s %s/%s %s %v %s", b.Name, b.Spent, b.Budget, b.Currency, b.AlertAt, b.OverBudget))
		}
		if got := strings.Join(lines, ", "); got != want {
			t.Errorf("%q: got  %s\nwant %s", cluster, got, want)
		}
	}
}

func TestCostBudgetsWithoutDatabase(t *testing.T) {
	s := open(t, testdb.New(t))
	s.Close()
	if _, err := s.CostBudgets(t.Context(), thisMonth, ""); err == nil {
		t.Error("no error")
	}
}
