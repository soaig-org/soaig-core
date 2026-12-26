package config_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/config"
)

func budgetsOf(s *config.Snapshot) string {
	names := map[string]string{}
	for _, service := range s.Services {
		names[service.ID] = service.Name
	}
	for _, route := range s.Routes {
		names[route.ID] = route.Name
	}
	for _, consumer := range s.Consumers {
		names[consumer.ID] = consumer.Name
	}
	var lines []string
	for _, b := range s.CostBudgets {
		lines = append(lines, fmt.Sprintf("%s:%s/%s/%s %v %s", b.Workspace, names[b.Service], names[b.Route], names[b.Consumer], b.Budget, b.Currency))
	}
	slices.Sort(lines)
	return strings.Join(lines, ", ")
}

func TestCostBudgets(t *testing.T) {
	budget := func(name, scope, options string) string {
		return "  - {name: " + name + ", plugin: pricing, " + scope + "config: {price: 0.1" + options + "}}\n"
	}
	main := parse(t, complete+"plugins:\n"+
		budget("all", "", ", budget: 100, over_budget: block")+
		budget("free", "service: secure, ", "")+
		budget("told", "service: other, ", ", budget: 5")+
		budget("off", "consumer: batch, enabled: false, ", ", budget: 5, over_budget: block")+
		budget("app", "service: orders, consumer: app, ", ", budget: 2.5, currency: USD, over_budget: block"))
	team := parse(t, "workspace: team\nservices: [{name: s, host: a.b}]\nplugins:\n"+budget("team", "service: s, ", ", budget: 7, over_budget: block"))
	s := compile(t, main, team)
	if got, want := budgetsOf(s), "default:// 100 EUR, default:orders//app 2.5 USD, team:s// 7 EUR"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	s.Clusters = map[string]config.SnapshotCluster{"one": {Workspaces: []string{"team"}}}
	if got := budgetsOf(s.Restrict("one")); got != "team:s// 7 EUR" {
		t.Errorf("a cluster received %s", got)
	}
	for _, options := range []string{", budget: 0", ", budget: 1, over_budget: stop", ", budget: 1, alert_at: 1.5"} {
		if _, err := catalog(t).ParseFile([]byte("format: soaig/v1\nplugins:\n" + budget("p", "", options))); err == nil {
			t.Errorf("%s is accepted", options)
		}
	}
}

func TestCostBudgetsOfEachConsumer(t *testing.T) {
	s := compile(t, parse(t, complete+`plugins:
  - {name: a-each, plugin: pricing, config: {token_prices: [{input: 1, output: 2}], consumer_budget: 20, budget: 500, over_budget: block}}
  - {name: b-app, plugin: pricing, consumer: app, config: {price: 0, budget: 100}}
  - {name: c-batch, plugin: pricing, service: orders, consumer: batch, config: {price: 0, consumer_budget: 5, over_budget: block}}
  - {name: d-told, plugin: pricing, service: orders, config: {price: 0, consumer_budget: 5}}
`))
	if got := budgetsOf(s); got != "default:// 500 EUR" {
		t.Errorf("shared: got %s", got)
	}
	var lines []string
	for _, b := range s.ConsumerCostBudgets {
		who := ""
		for _, id := range append([]string{b.Consumer}, b.Except...) {
			who += "/" + s.Consumers[id].Name
		}
		lines = append(lines, fmt.Sprintf("%v%s", b.Budget, who))
	}
	if got := strings.Join(lines, ", "); got != "20//app, 5/batch" {
		t.Errorf("got %s", got)
	}
	s.Clusters = map[string]config.SnapshotCluster{"one": {Workspaces: []string{"team"}}}
	if got := s.Restrict("one").ConsumerCostBudgets; len(got) != 0 {
		t.Errorf("a cluster received %v", got)
	}
}
