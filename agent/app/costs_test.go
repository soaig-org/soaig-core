package app_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// ReportCosts refuses the first reports, then keeps the others.
func (c *controlPlane) ReportCosts(_ context.Context, costs *syncpb.Costs) (*syncpb.CostsSaved, error) {
	if c.refusals.Add(-1) >= 0 {
		return nil, errors.New("the database is lost")
	}
	c.costs <- costs
	if costs.GetBudgets() {
		return &syncpb.CostsSaved{Budgets: []byte(`{"spent":{"b1":3}}`)}, nil
	}
	return &syncpb.CostsSaved{}, nil
}

func (f fixture) nextCosts(t *testing.T) string {
	t.Helper()
	select {
	case c := <-f.plane.costs:
		return fmt.Sprintf("%s %s.%d %s", c.GetCluster(), c.GetRun(), c.GetSequence(), c.GetItems())
	case <-time.After(10 * time.Second):
		t.Fatal("no costs")
		return ""
	}
}

// count answers with the costs of the gateway, unless the agent knows them.
func (g *gateway) count(sequence int) {
	version := fmt.Sprintf("r1.%d", sequence)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.costs = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("version") == version {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("X-Version", version)
		_, _ = fmt.Fprintf(w, `{"run":"r1","sequence":%d,"items":[{"calls":%d}]}`, sequence, sequence)
	}
}

func TestCostsAreSentOnce(t *testing.T) {
	f := setup(t)
	f.config.Cluster = "payments"
	f.plane.refusals.Store(2)
	f.gateway.count(1)
	f.startGateway(t)
	f.startAgent(t)
	if got := f.nextCosts(t); got != `payments r1.1 [{"calls":1}]` {
		t.Errorf("got %s", got)
	}
	time.Sleep(3 * f.config.ReportPeriod)
	f.gateway.count(2)
	if got := f.nextCosts(t); got != `payments r1.2 [{"calls":2}]` {
		t.Errorf("got %s", got)
	}
}

func TestLastCostsOfAGateway(t *testing.T) {
	f := setup(t)
	f.plane.refusals.Store(1)
	file := filepath.Join(filepath.Dir(f.config.Snapshot), "costs-r1.json")
	if err := os.WriteFile(file, []byte(`{"run":"r1","sequence":3,"items":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.startAgent(t) // the gateway is gone
	if got := f.nextCosts(t); got != " r1.3 []" {
		t.Errorf("got %s", got)
	}
	for exists(file) {
		time.Sleep(time.Millisecond)
	}
}

func exists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

// The others are still sent.
func TestUnreadableCosts(t *testing.T) {
	f := setup(t)
	folder := filepath.Dir(f.config.Snapshot)
	if err := os.Mkdir(filepath.Join(folder, "costs-a.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(folder, "costs-b.json")
	for file, content := range map[string]string{broken: "{", filepath.Join(folder, "costs-c.json"): `{"run":"c","sequence":1,"items":[]}`} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.gateway.mu.Lock()
	f.gateway.costs = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "{") // cut short
	}
	f.gateway.mu.Unlock()
	f.startGateway(t)
	f.startAgent(t)
	if got := f.nextCosts(t); got != " c.1 []" {
		t.Errorf("got %s", got)
	}
}

// The gateway learns what the others spent, at once when it has a new configuration.
func TestBudgetsAreGivenToTheGateway(t *testing.T) {
	f := setup(t)
	received, answers := make(chan string, 10), []int{http.StatusBadRequest, http.StatusNoContent}
	f.gateway.mu.Lock()
	f.gateway.costs = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"run":"r1","sequence":0,"items":[],"budgets":true}`)
	}
	f.gateway.budgets = func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(answers[0])
		answers = answers[len(answers)-1:]
		received <- r.Method + string(body)
	}
	f.gateway.mu.Unlock()
	f.config.ReportPeriod = time.Minute
	f.startGateway(t)
	f.startAgent(t)
	next := func() {
		t.Helper()
		select {
		case got := <-received:
			if got != `POST{"spent":{"b1":3}}` {
				t.Errorf("got %s", got)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("nothing is received")
		}
	}
	next()
	c := f.accept(t)
	c.hello(t)
	c.push(t, `{"version":9}`, f.key)
	next()
}
