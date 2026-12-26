package config

import "encoding/json"

// PluginPricing is the plugin that gives a price to the calls, and budgets to spend.
const PluginPricing = "pricing"

// BlockOverBudget is the value of over_budget that refuses the calls.
const BlockOverBudget = "block"

// budgetScope is what a budget covers, whoever calls.
type budgetScope struct{ workspace, service, route string }

func (b SnapshotCostBudget) scope() budgetScope { return budgetScope{b.Workspace, b.Service, b.Route} }

// costBudgets collects the budgets that stop calls. A route needs every one that covers
// it, while resolve only keeps its most specific price: the budget of an API must hold for
// a consumer that has a price of its own.
type costBudgets struct {
	shared, each []SnapshotCostBudget
	// owners are the consumers that have a budget of their own, by scope.
	owners map[budgetScope][]string
}

func (b *costBudgets) add(e Entity, spec PluginSpec) {
	if spec.Plugin != PluginPricing {
		return
	}
	var config struct {
		Budget         float64 `json:"budget"`
		ConsumerBudget float64 `json:"consumer_budget"`
		Currency       string  `json:"currency"`
		OverBudget     string  `json:"over_budget"`
	}
	_ = json.Unmarshal(spec.Config, &config) // the schema of the plugin accepted it
	budget := SnapshotCostBudget{
		ID: e.ID, Workspace: e.Workspace, Service: spec.Service, Route: spec.Route, Consumer: spec.Consumer, Currency: config.Currency,
	}
	if spec.Consumer != "" && config.Budget+config.ConsumerBudget > 0 {
		if b.owners == nil {
			b.owners = map[budgetScope][]string{}
		}
		b.owners[budget.scope()] = append(b.owners[budget.scope()], spec.Consumer)
	}
	if config.OverBudget != BlockOverBudget {
		return
	}
	if budget.Budget = config.Budget; budget.Budget > 0 {
		b.shared = append(b.shared, budget)
	}
	if budget.Budget = config.ConsumerBudget; budget.Budget > 0 {
		b.each = append(b.each, budget)
	}
}

// ofConsumers returns the budgets that each consumer has for itself. The ones that have
// another in the same scope are left out, even when theirs only warns.
func (b *costBudgets) ofConsumers() []SnapshotCostBudget {
	for i, budget := range b.each {
		if budget.Consumer == "" {
			b.each[i].Except = b.owners[budget.scope()]
		}
	}
	return b.each
}
