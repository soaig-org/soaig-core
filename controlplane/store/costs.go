package store

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// CostReport holds the calls that a gateway counted since it started, and their tokens.
type CostReport struct {
	Gateway, Cluster string
	// Run names one start of the gateway, and Sequence orders its reports.
	Run      string
	Sequence uint64
	Items    json.RawMessage
}

// Cost is what the calls of a consumer to a route cost over a month, at one price, or the
// tokens of one kind that these calls consumed.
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
	// Provider and the fields below are only for tokens. Calls is then 0, and Price is the
	// one of a million tokens. Provider is the service that answered.
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
	TokenType string `json:"token_type,omitempty"`
	Tokens    int64  `json:"tokens,omitempty"`
}

// CostMonth is a month where a workspace has costs.
type CostMonth struct{ Month, Workspace string }

// costTable is a table that adds what the gateways count: columns names a line, and total
// is the field of the report that counts it. A line without this field is for another table.
type costTable struct{ name, columns, total string }

var costTables = []costTable{
	{"costs", "month, workspace, service, route, consumer, price, currency", "calls"},
	{"token_costs", "month, workspace, service, route, consumer, provider, model, token_type, price, currency", "tokens"},
}

const costFields = `month text, workspace text, service text, route text, consumer text, provider text, model text, token_type text,
	price numeric, currency text, calls bigint, tokens bigint`

// addCosts adds the difference between two reports of the same run. A gateway of a
// cluster only speaks for the workspaces that it serves. The oldest months are left out:
// ForgetCostReports may have removed what was already counted of them.
func (t costTable) addCosts() string {
	return strings.NewReplacer("{table}", t.name, "{columns}", t.columns, "{total}", t.total, "{fields}", costFields).Replace(
		`INSERT INTO {table} ({columns}, {total})
		SELECT {columns}, sum(new.{total} - COALESCE(old.{total}, 0))
		FROM jsonb_to_recordset($1) AS new ({fields})
		LEFT JOIN (SELECT {columns}, {total} FROM jsonb_to_recordset($2) AS known ({fields}) WHERE {total} IS NOT NULL) AS old
			USING ({columns})
		WHERE new.{total} > COALESCE(old.{total}, 0)
			AND month >= to_char((now() AT TIME ZONE 'UTC') - interval '1 month', 'YYYY-MM')
			AND workspace IN (SELECT name FROM workspaces)
			AND ($3 = '' OR workspace IN (SELECT workspace FROM cluster_workspaces WHERE cluster = $3))
		GROUP BY {columns}
		-- The same order for every gateway: two of them never wait for each other.
		ORDER BY {columns}
		ON CONFLICT ({columns}) DO UPDATE SET {total} = {table}.{total} + excluded.{total}`)
}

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
		for _, table := range costTables {
			if _, err := tx.Exec(ctx, table.addCosts(), r.Items, known, r.Cluster); err != nil {
				return err
			}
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

// costOfAMillion multiplies exact numbers: the prices of the tokens are for a million.
const costOfAMillion = "price * tokens * 0.000001"

// Costs lists the costs of a month, in one workspace or in all of them.
func (s *Store) Costs(ctx context.Context, month, workspace string) ([]Cost, error) {
	rows, err := s.pool.Query(ctx, `SELECT workspace, service, route, consumer, trim_scale(price)::text, currency, calls, trim_scale(cost)::text,
			provider, model, token_type, tokens
		FROM (SELECT month, workspace, service, route, consumer, price, currency, calls, price * calls AS cost,
				'' AS provider, '' AS model, '' AS token_type, 0 AS tokens FROM costs
			UNION ALL SELECT month, workspace, service, route, consumer, price, currency, 0, `+costOfAMillion+`,
				provider, model, token_type, tokens FROM token_costs) AS lines
		WHERE month = $1 AND ($2 = '' OR workspace = $2)
		ORDER BY workspace, service, route, consumer, currency, provider, model, token_type, price`,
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
	// EachConsumer is true when every consumer has this budget for itself. There is one
	// CostBudget for each one that spent something, and Consumer is empty for the calls
	// without consumer.
	EachConsumer bool `json:"each_consumer,omitempty"`
}

// costBudgets finds what is spent of each budget. A consumer that has a budget of its own,
// in the same service and route, does not have the one of the others.
const costBudgets = `WITH plugins AS (
		SELECT id::text, workspace, name, COALESCE(spec->>'service', '') AS service, COALESCE(spec->>'route', '') AS route,
			COALESCE(spec->>'consumer', '') AS consumer, spec->'config'->>'currency' AS currency,
			(spec->'config'->>'budget')::numeric AS budget, (spec->'config'->>'consumer_budget')::numeric AS consumer_budget,
			(spec->'config'->>'alert_at')::float8 AS alert_at, spec->'config'->>'over_budget' AS over_budget
		FROM entities
		WHERE kind = $2 AND spec->>'plugin' = $3 AND (spec->>'enabled')::boolean IS NOT FALSE
			AND spec->'config' ?| '{budget,consumer_budget}'
			AND ($4 = '' OR workspace IN (SELECT workspace FROM cluster_workspaces WHERE cluster = $4))),
	spent AS (
		SELECT workspace, service, route, consumer, currency, sum(cost) AS cost
		FROM (SELECT month, workspace, service, route, consumer, currency, price * calls AS cost FROM costs
			UNION ALL SELECT month, workspace, service, route, consumer, currency, ` + costOfAMillion + ` FROM token_costs) AS lines
		WHERE month = $1 GROUP BY workspace, service, route, consumer, currency),
	covered AS (
		SELECT p.id, s.consumer, s.cost FROM plugins p JOIN spent s
			ON s.workspace = p.workspace AND s.currency = p.currency
				AND p.service IN ('', s.service) AND p.route IN ('', s.route) AND p.consumer IN ('', s.consumer))
	SELECT id, workspace, name, service, route, consumer, currency, trim_scale(budget)::text AS amount,
		trim_scale(COALESCE((SELECT sum(cost) FROM covered c WHERE c.id = p.id), 0))::text AS spent, alert_at, over_budget, false AS each_consumer
	FROM plugins p WHERE budget IS NOT NULL
	UNION ALL
	SELECT p.id, p.workspace, p.name, p.service, p.route, c.consumer, p.currency, trim_scale(consumer_budget)::text,
		trim_scale(sum(c.cost))::text, alert_at, over_budget, true
	FROM plugins p JOIN covered c ON c.id = p.id
	WHERE consumer_budget IS NOT NULL AND NOT EXISTS (SELECT FROM plugins own
		WHERE own.id <> p.id AND own.workspace = p.workspace AND own.service = p.service AND own.route = p.route AND own.consumer = c.consumer)
	GROUP BY p.id, p.workspace, p.name, p.service, p.route, c.consumer, p.currency, consumer_budget, alert_at, over_budget
	ORDER BY workspace, name, each_consumer, consumer`

// CostBudgets lists the budgets and what was spent of them in a month. A cluster only
// knows those of the workspaces that it serves. An empty name accepts everything.
func (s *Store) CostBudgets(ctx context.Context, month, cluster string) ([]CostBudget, error) {
	rows, err := s.pool.Query(ctx, costBudgets, month, config.KindPlugin, config.PluginPricing, cluster)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[CostBudget])
}
