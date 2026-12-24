package store

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// CostReport holds the calls that a gateway counted since it started.
type CostReport struct {
	Gateway, Cluster string
	// Run names one start of the gateway, and Sequence orders its reports.
	Run      string
	Sequence uint64
	Items    json.RawMessage
}

// Cost is what the calls of a consumer to a route cost over a month, at one price.
type Cost struct {
	Workspace string `json:"workspace"`
	Service   string `json:"service"`
	Route     string `json:"route"`
	Consumer  string `json:"consumer,omitempty"`
	// Price and Cost are exact, which a float is not.
	Price    json.Number `json:"price"`
	Currency string      `json:"currency"`
	Calls    int64       `json:"calls"`
	Cost     json.Number `json:"cost"`
}

// CostMonth is a month where a workspace has costs.
type CostMonth struct{ Month, Workspace string }

const costColumns = "month text, workspace text, service text, route text, consumer text, price numeric, currency text, calls bigint"

// addCosts adds the difference between two reports of the same run. A gateway of a
// cluster only speaks for the workspaces that it serves. The oldest months are left out:
// ForgetCostReports may have removed what was already counted of them.
const addCosts = `INSERT INTO costs (month, workspace, service, route, consumer, price, currency, calls)
	SELECT month, workspace, service, route, consumer, price, currency, sum(new.calls - COALESCE(old.calls, 0))
	FROM jsonb_to_recordset($1) AS new (` + costColumns + `)
	LEFT JOIN jsonb_to_recordset($2) AS old (` + costColumns + `)
		USING (month, workspace, service, route, consumer, price, currency)
	WHERE new.calls > COALESCE(old.calls, 0)
		AND month >= to_char((now() AT TIME ZONE 'UTC') - interval '1 month', 'YYYY-MM')
		AND workspace IN (SELECT name FROM workspaces)
		AND ($3 = '' OR workspace IN (SELECT workspace FROM cluster_workspaces WHERE cluster = $3))
	GROUP BY month, workspace, service, route, consumer, price, currency
	-- The same order for every gateway: two of them never wait for each other.
	ORDER BY month, workspace, service, route, consumer, price, currency
	ON CONFLICT (month, workspace, service, route, consumer, price, currency)
		DO UPDATE SET calls = costs.calls + excluded.calls`

// SaveCosts adds what is new in a report. The same report twice counts once.
func (s *Store) SaveCosts(ctx context.Context, r CostReport) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO cost_reports (gateway, run) VALUES ($1, $2) ON CONFLICT DO NOTHING", r.Gateway, r.Run)
		if err != nil {
			return err
		}
		var sequence uint64
		var known json.RawMessage
		err = tx.QueryRow(ctx, "SELECT sequence, items FROM cost_reports WHERE gateway = $1 AND run = $2 FOR UPDATE", r.Gateway, r.Run).
			Scan(&sequence, &known)
		if err != nil || r.Sequence <= sequence {
			return err
		}
		if _, err := tx.Exec(ctx, addCosts, r.Items, known, r.Cluster); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE cost_reports SET sequence = $3, items = $4, reported_at = now() WHERE gateway = $1 AND run = $2",
			r.Gateway, r.Run, r.Sequence, r.Items)
		return err
	})
}

// ForgetCostReports removes the reports of the gateways that left. After 70 days, all
// that a report counted belongs to months that SaveCosts does not accept any more.
func (s *Store) ForgetCostReports(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM cost_reports WHERE reported_at < now() - interval '70 days'")
	return err
}

// Costs lists the costs of a month, in one workspace or in all of them.
func (s *Store) Costs(ctx context.Context, month, workspace string) ([]Cost, error) {
	rows, err := s.pool.Query(ctx, `SELECT workspace, service, route, consumer, trim_scale(price)::text, currency, calls, trim_scale(price * calls)::text
		FROM costs WHERE month = $1 AND ($2 = '' OR workspace = $2) ORDER BY workspace, service, route, consumer, currency, price`,
		month, workspace)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Cost])
}

// CostMonths lists the months where each workspace has costs, the latest first.
func (s *Store) CostMonths(ctx context.Context) ([]CostMonth, error) {
	rows, err := s.pool.Query(ctx, "SELECT DISTINCT month, workspace FROM costs ORDER BY month DESC, workspace")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[CostMonth])
}

// CostBudget is what the calls of a workspace may cost in a month: all of them, or those
// of a service, a route or a consumer.
type CostBudget struct {
	ID        string `json:"plugin_id"`
	Workspace string `json:"workspace"`
	// Name is the one of the plugin that sets the budget.
	Name     string      `json:"name"`
	Service  string      `json:"service,omitempty"`
	Route    string      `json:"route,omitempty"`
	Consumer string      `json:"consumer,omitempty"`
	Currency string      `json:"currency"`
	Budget   json.Number `json:"budget"`
	Spent    json.Number `json:"spent"`
	AlertAt  float64     `json:"alert_at"`
	// OverBudget is "alert" or "block".
	OverBudget string `json:"over_budget"`
}

// CostBudgets lists the budgets and what was spent of them in a month. A cluster only
// knows those of the workspaces that it serves. An empty name accepts everything.
func (s *Store) CostBudgets(ctx context.Context, month, cluster string) ([]CostBudget, error) {
	rows, err := s.pool.Query(ctx, `WITH budgets AS (
			SELECT id::text, workspace, name, COALESCE(spec->>'service', '') AS service, COALESCE(spec->>'route', '') AS route,
				COALESCE(spec->>'consumer', '') AS consumer, spec->'config'->>'currency' AS currency,
				(spec->'config'->>'budget')::numeric AS budget, (spec->'config'->>'alert_at')::float8 AS alert_at,
				spec->'config'->>'over_budget' AS over_budget
			FROM entities
			WHERE kind = $2 AND spec->>'plugin' = $3 AND (spec->>'enabled')::boolean IS NOT FALSE AND spec->'config' ? 'budget'
				AND ($4 = '' OR workspace IN (SELECT workspace FROM cluster_workspaces WHERE cluster = $4)))
		SELECT id, workspace, name, service, route, consumer, currency, trim_scale(budget)::text, trim_scale(spent)::text, alert_at, over_budget
		FROM budgets b CROSS JOIN LATERAL (
			SELECT COALESCE(sum(price * calls), 0) AS spent FROM costs c
			WHERE c.month = $1 AND c.workspace = b.workspace AND c.currency = b.currency
				AND b.service IN ('', c.service) AND b.route IN ('', c.route) AND b.consumer IN ('', c.consumer)) AS costs
		ORDER BY workspace, name`,
		month, config.KindPlugin, config.PluginPricing, cluster)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[CostBudget])
}
