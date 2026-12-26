package adminapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

func costsOf(months ...string) fakeStore {
	s := fakeStore{costs: []store.Cost{
		{Workspace: "bank", Service: "pay", Route: "pay", Price: "0.1", Currency: "EUR", Calls: 3, Cost: "0.3"},
		{Workspace: "shop", Service: "orders", Route: "read", Consumer: "ann", Price: "0.00001", Currency: "EUR", Calls: 12, Cost: "0.00012"},
		{
			Workspace: "shop", Service: "ai", Route: "ai", Consumer: "ann", Price: "1.25", Currency: "USD", Cost: "0.005",
			Provider: "openai", Model: "gpt-5", TokenType: "input", Tokens: 4000,
		},
	}}
	for _, month := range months {
		s.months = append(s.months, store.CostMonth{Month: month, Workspace: "bank"}, store.CostMonth{Month: month, Workspace: "shop"})
	}
	s.months = append(s.months, store.CostMonth{Month: "2025-11", Workspace: "shop"})
	return s
}

func costsClient(t *testing.T, s fakeStore) client {
	t.Helper()
	return client{t: t, handler: handler(t, s, func() time.Time { return now })}
}

func TestCosts(t *testing.T) {
	c := costsClient(t, costsOf("2026-01", "2025-12"))
	for query, want := range map[string]string{
		"":                               "2026-01 [2026-01 2025-12 2025-11] bank:0.3 shop:0.00012 shop:0.005",
		"?month=2026-01&workspace=bank":  "2026-01 [2026-01 2025-12] bank:0.3",
		"?month=2025-12&format=json":     "2025-12 [2026-01 2025-12 2025-11]",
		"?month=2026-01&workspace=other": "2026-01 []",
	} {
		document := c.do("GET", "/v1/costs"+query, "", http.StatusOK)
		got := fmt.Sprintf("%v %v", document["month"], document["months"])
		for _, item := range document["items"].([]any) {
			cost := item.(map[string]any)
			got += fmt.Sprintf(" %v:%v", cost["workspace"], cost["cost"])
			if _, found := cost["consumer"]; found != (cost["workspace"] == "shop") {
				t.Errorf("consumer of %v", cost)
			}
		}
		if got != want {
			t.Errorf("%s: got  %s\nwant %s", query, got, want)
		}
	}
	for _, query := range []string{"?month=2026-13", "?month=1", "?format=pdf"} {
		c.do("GET", "/v1/costs"+query, "", http.StatusBadRequest)
	}
}

func TestCostsAsAFile(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/v1/costs?format=csv", http.NoBody)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler(t, costsOf("2026-01"), func() time.Time { return now }).ServeHTTP(response, request)
	const want = `month,workspace,service,route,consumer,price,currency,calls,cost,provider,model,token_type,tokens
2026-01,bank,pay,pay,,0.1,EUR,3,0.3,,,,0
2026-01,shop,orders,read,ann,0.00001,EUR,12,0.00012,,,,0
2026-01,shop,ai,ai,ann,1.25,USD,0,0.005,openai,gpt-5,input,4000
`
	if got := response.Body.String(); got != want {
		t.Errorf("got %s", got)
	}
	header := response.Header()
	if header.Get("Content-Type") != "text/csv; charset=utf-8" || !strings.Contains(header.Get("Content-Disposition"), `"costs-2026-01.csv"`) {
		t.Errorf("got %v", header)
	}
}

func TestCostsWithoutDatabase(t *testing.T) {
	lost, broken := costsOf("2026-01"), errors.New("broken")
	lost.costsError = broken
	costsClient(t, lost).do("GET", "/v1/costs", "", http.StatusInternalServerError)
	lost.costsError, lost.monthsError = nil, broken
	costsClient(t, lost).do("GET", "/v1/costs", "", http.StatusInternalServerError)
}

// Each person only sees the workspaces that they may read, months included.
func TestCostsFollowTheRights(t *testing.T) {
	c, s := newClient(t)
	c.do("POST", "/v1/workspaces", `{"name":"shop"}`, http.StatusCreated)
	reader := c.signIn("reader", `"roles":{"shop":"viewer"}`)
	month := time.Now().UTC().Format("2006-01")
	report := store.CostReport{Gateway: "a", Run: "r", Sequence: 1}
	report.Items, _ = json.Marshal([]map[string]any{
		{"month": month, "workspace": "shop", "service": "s", "route": "r", "consumer": "", "price": 1, "currency": "EUR", "calls": 1},
		{"month": month, "workspace": "default", "service": "s", "route": "r", "consumer": "", "price": 1, "currency": "EUR", "calls": 1},
	})
	if err := s.SaveCosts(t.Context(), report); err != nil {
		t.Fatal(err)
	}
	workspaces := func(c client) []string {
		var found []string
		for _, item := range c.do("GET", "/v1/costs", "", http.StatusOK)["items"].([]any) {
			found = append(found, item.(map[string]any)["workspace"].(string))
		}
		return found
	}
	if got := workspaces(c); !slices.Equal(got, []string{"default", "shop"}) {
		t.Errorf("administrator: got %v", got)
	}
	if got := workspaces(reader); !slices.Equal(got, []string{"shop"}) {
		t.Errorf("reader: got %v", got)
	}
}

func TestCostBudgets(t *testing.T) {
	c := costsClient(t, fakeStore{costBudgets: []store.CostBudget{
		{ID: "1", Workspace: "bank", Name: "loans", Service: "loans", Currency: "EUR", Budget: "10", Spent: "2.5", AlertAt: 0.8, OverBudget: "alert"},
		{ID: "2", Workspace: "shop", Name: "all", Currency: "EUR", Budget: "1", Spent: "0", AlertAt: 0.8, OverBudget: "block"},
	}})
	for query, want := range map[string]string{"": "loans 2.5/10 all 0/1 ", "?workspace=shop": "all 0/1 ", "?workspace=none": ""} {
		document, got := c.do("GET", "/v1/cost-budgets"+query, "", http.StatusOK), ""
		for _, item := range document["items"].([]any) {
			b := item.(map[string]any)
			got += fmt.Sprintf("%v %v/%v ", b["name"], b["spent"], b["budget"])
		}
		month := now.UTC()
		reset := time.Date(month.Year(), month.Month()+1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
		if got != want || document["month"] != month.Format("2006-01") || document["resets_at"] != reset {
			t.Errorf("%s: got %q in %v", query, got, document)
		}
	}
	costsClient(t, fakeStore{costBudgetsError: errBroken}).do("GET", "/v1/cost-budgets", "", http.StatusInternalServerError)
}

func TestCostBudgetsFollowTheRights(t *testing.T) {
	c, _ := newClient(t)
	c.do("POST", "/v1/workspaces", `{"name":"shop"}`, http.StatusCreated)
	reader := c.signIn("reader", `"roles":{"shop":"viewer"}`)
	for _, workspace := range []string{"default", "shop"} {
		c.do("POST", "/v1/workspaces/"+workspace+"/plugins", `{"name":"price","plugin":"pricing","config":{"price":1,"budget":9}}`, http.StatusCreated)
	}
	for caller, want := range map[*client]int{&c: 2, &reader: 1} {
		if items := caller.do("GET", "/v1/cost-budgets", "", http.StatusOK)["items"].([]any); len(items) != want {
			t.Errorf("got %v, want %d", items, want)
		}
	}
}
