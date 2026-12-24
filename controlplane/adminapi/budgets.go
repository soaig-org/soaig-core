package adminapi

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// budgetKey names a budget of a consumer in one of its windows.
type budgetKey struct {
	Workspace string   `json:"workspace"`
	Consumer  string   `json:"consumer"`
	PluginID  string   `json:"plugin_id"`
	Window    string   `json:"window"`
	Limit     int64    `json:"limit"`
	ResetsAt  unixTime `json:"resets_at"`
}

func (k budgetKey) compare(other budgetKey) int {
	return cmp.Or(cmp.Compare(k.Workspace, other.Workspace), cmp.Compare(k.Consumer, other.Consumer),
		cmp.Compare(k.Window, other.Window), cmp.Compare(k.PluginID, other.PluginID),
		k.ResetsAt.Compare(other.ResetsAt.Time), cmp.Compare(k.Limit, other.Limit))
}

// budgetUse is what gateways counted. Lua may write a large number with an exponent,
// which only a float accepts.
type budgetUse struct {
	Used       float64  `json:"used"`
	Shared     bool     `json:"shared"`
	LastUsedAt unixTime `json:"last_used_at"`
}

type tokenBudget struct {
	budgetKey
	budgetUse
	Remaining float64 `json:"remaining"`
}

// budgetSource is who counts: a gateway alone, or a cluster with one Redis.
type budgetSource struct {
	cluster string
	gateway int
}

// tokenBudgets joins the reports of the gateways, written by dataplane/soaig/budgets.lua.
type tokenBudgets struct {
	uses     map[budgetKey]map[budgetSource]budgetUse
	gateways int
}

// add keeps what a report says of the budgets that wanted accepts.
func (t *tokenBudgets) add(cluster string, report []tokenBudget, wanted func(budgetKey) bool) {
	t.gateways++
	for _, budget := range report {
		if !wanted(budget.budgetKey) {
			continue
		}
		source := budgetSource{cluster: cluster}
		if !budget.Shared {
			source.gateway = t.gateways
		}
		sources := t.uses[budget.budgetKey]
		if sources == nil {
			sources = map[budgetSource]budgetUse{}
			t.uses[budget.budgetKey] = sources
		}
		// Gateways that share a count all give the total: the one that used it last
		// knows it best.
		if known, found := sources[source]; !found || budget.LastUsedAt.After(known.LastUsedAt.Time) {
			sources[source] = budget.budgetUse
		}
	}
}

func (t *tokenBudgets) sorted() []tokenBudget {
	budgets := []tokenBudget{}
	for key, sources := range t.uses {
		total := tokenBudget{budgetKey: key, budgetUse: budgetUse{Shared: true}}
		for _, use := range sources {
			total.Used += use.Used
			total.Shared = total.Shared && use.Shared
			if use.LastUsedAt.After(total.LastUsedAt.Time) {
				total.LastUsedAt = use.LastUsedAt
			}
		}
		total.Remaining = max(0, float64(key.Limit)-total.Used)
		budgets = append(budgets, total)
	}
	slices.SortFunc(budgets, func(x, y tokenBudget) int { return x.compare(y.budgetKey) })
	return budgets
}

func (s *server) listTokenBudgets(w http.ResponseWriter, r *http.Request) error {
	items, err := s.currentBudgets(r.Context(), r.URL.Query().Get("workspace"), r.URL.Query().Get("consumer"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

// currentBudgets joins what the consumers used. An empty name accepts everything.
func (s *server) currentBudgets(ctx context.Context, workspace, consumer string) ([]tokenBudget, error) {
	joined := tokenBudgets{uses: map[budgetKey]map[budgetSource]budgetUse{}}
	err := s.joinReports(ctx, s.Store.TokenBudgets, func(latest store.Report, allowed func(string) bool) error {
		var report []tokenBudget
		if err := json.Unmarshal(latest.Content, &report); err != nil {
			return err
		}
		joined.add(latest.Cluster, report, func(budget budgetKey) bool {
			return allowed(budget.Workspace) && (workspace == "" || budget.Workspace == workspace) &&
				(consumer == "" || budget.Consumer == consumer) && budget.ResetsAt.After(s.Now())
		})
		return nil
	})
	return joined.sorted(), err
}
