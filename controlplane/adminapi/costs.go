package adminapi

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

const monthLayout = "2006-01"

func badRequest(message string) *apiError {
	return &apiError{http.StatusBadRequest, "bad_request", message}
}

// wantedMonth is the current one by default. Months are in UTC, as in the gateways.
func (s *server) wantedMonth(r *http.Request) (string, error) {
	month := r.URL.Query().Get("month")
	if month == "" {
		return s.Now().UTC().Format(monthLayout), nil
	}
	if _, err := time.Parse(monthLayout, month); err != nil {
		return "", badRequest("month must look like 2026-12.")
	}
	return month, nil
}

// costMonths lists the months where the caller can read a cost, the latest first.
func (s *server) costMonths(r *http.Request, workspace string) ([]string, error) {
	all, err := s.Store.CostMonths(r.Context())
	if err != nil {
		return nil, err
	}
	c, months := callerOf(r), []string{}
	for _, found := range all {
		if c.In(found.Workspace) != "" && (workspace == "" || found.Workspace == workspace) {
			months = append(months, found.Month)
		}
	}
	return slices.Compact(months), nil
}

func (s *server) getCosts(w http.ResponseWriter, r *http.Request) error {
	month, err := s.wantedMonth(r)
	if err != nil {
		return err
	}
	format, workspace := r.URL.Query().Get("format"), r.URL.Query().Get("workspace")
	if format != "" && format != "json" && format != "csv" {
		return badRequest("format must be json or csv.")
	}
	costs, err := s.Store.Costs(r.Context(), month, workspace)
	if err != nil {
		return err
	}
	c := callerOf(r)
	costs = slices.DeleteFunc(costs, func(cost store.Cost) bool { return c.In(cost.Workspace) == "" })
	if format == "csv" {
		writeCosts(w, month, costs)
		return nil
	}
	months, err := s.costMonths(r, workspace)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"month": month, "months": months, "items": costs})
	return nil
}

// writeCosts answers with a file for a spreadsheet. The names hold no character that
// one would take for a formula.
func writeCosts(w http.ResponseWriter, month string, costs []store.Cost) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"costs-%s.csv\"", month))
	lines := csv.NewWriter(w)
	_ = lines.Write([]string{"month", "workspace", "service", "route", "consumer", "price", "currency", "calls", "cost", "provider", "model", "token_type", "tokens"})
	for _, c := range costs {
		_ = lines.Write([]string{
			month, c.Workspace, c.Service, c.Route, c.Consumer, c.Price.String(), c.Currency, strconv.FormatInt(c.Calls, 10), c.Cost.String(),
			c.Provider, c.Model, c.TokenType, strconv.FormatInt(c.Tokens, 10),
		})
	}
	lines.Flush() // the client may be gone
}

// listCostBudgets tells what is spent of the budgets this month.
func (s *server) listCostBudgets(w http.ResponseWriter, r *http.Request) error {
	now, workspace := s.Now().UTC(), r.URL.Query().Get("workspace")
	budgets, err := s.Store.CostBudgets(r.Context(), now.Format(monthLayout), "")
	if err != nil {
		return err
	}
	c := callerOf(r)
	budgets = slices.DeleteFunc(budgets, func(b store.CostBudget) bool {
		return c.In(b.Workspace) == "" || workspace != "" && b.Workspace != workspace
	})
	reply(w, http.StatusOK, map[string]any{
		"month": now.Format(monthLayout), "resets_at": time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC), "items": budgets,
	})
	return nil
}
