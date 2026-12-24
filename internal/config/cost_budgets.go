package config

import "encoding/json"

// PluginPricing is the plugin that gives a price to the calls, and budgets to spend.
const PluginPricing = "pricing"

// BlockOverBudget is the value of over_budget that refuses the calls.
const BlockOverBudget = "block"

// addCostBudget tells the gateways the budgets that stop calls. A route needs every one
// that covers it, while resolve only keeps its most specific price: the budget of an API
// must hold for a consumer that has a price of its own.
func (c *compiler) addCostBudget(e Entity, spec PluginSpec) {
	if spec.Plugin != PluginPricing {
		return
	}
	var config struct {
		Budget     float64 `json:"budget"`
		Currency   string  `json:"currency"`
		OverBudget string  `json:"over_budget"`
	}
	_ = json.Unmarshal(spec.Config, &config) // the schema of the plugin accepted it
	if config.Budget > 0 && config.OverBudget == BlockOverBudget {
		c.budgets = append(c.budgets, SnapshotCostBudget{
			ID: e.ID, Workspace: e.Workspace, Service: spec.Service, Route: spec.Route, Consumer: spec.Consumer,
			Currency: config.Currency, Budget: config.Budget,
		})
	}
}
