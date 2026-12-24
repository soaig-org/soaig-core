package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

const (
	// Files that the gateway leaves when it stops, see dataplane/soaig/costs.lua. It
	// waits for the agent, which looks for them often.
	lastCosts       = "costs-*.json"
	lastCostsPeriod = 250 * time.Millisecond
	costsTimeout    = 5 * time.Second
	// The memory of the gateway bounds the report under this.
	maxCostsBytes = 3800 << 10
)

// costsReport is written by the gateway.
type costsReport struct {
	Run      string          `json:"run"`
	Sequence uint64          `json:"sequence"`
	Items    json.RawMessage `json:"items"`
	// Budgets asks what every gateway spent.
	Budgets bool `json:"budgets"`
}

// costs carries the counts of the calls that have a price to the control plane, one
// report at a time: a report must never overtake another.
type costs struct {
	*agent
	// known is the version of the last counts that the control plane saved.
	known  string
	failed bool
	// answered tells whether the gateway answered the last time.
	answered bool
}

// follow works until ctx ends.
func (c *costs) follow(ctx context.Context) {
	ticker := time.NewTicker(lastCostsPeriod)
	defer ticker.Stop()
	var next, retry time.Time
	for {
		now := time.Now()
		if now.After(retry) && !c.attempt(ctx, c.sendFiles) {
			retry = now.Add(c.ReportPeriod)
		}
		if now.After(next) {
			next = now.Add(c.ReportPeriod)
			c.attempt(ctx, c.sendCurrent)
			if !c.answered { // the gateway is starting
				next = now
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-c.applied: // it may bring a budget that is already spent
			next = time.Time{}
		case <-ticker.C:
		}
	}
}

// attempt logs the first of several failures. Nothing is lost: the gateway keeps its
// totals.
func (c *costs) attempt(ctx context.Context, send func(context.Context) error) bool {
	err := send(ctx)
	if err != nil && !c.failed && ctx.Err() == nil {
		c.logger.Warn("the costs are not reported, they will be later", "error", err)
	}
	c.failed = err != nil
	return err == nil
}

// sendCurrent asks the gateway what is new.
func (c *costs) sendCurrent(ctx context.Context) error {
	counted, err := c.gateway.costs(ctx, c.known)
	c.answered = counted.answered
	if err != nil || counted.content == nil {
		return err
	}
	budgets, err := c.send(ctx, counted.content)
	if err != nil {
		return err
	}
	c.known = counted.version
	if len(budgets) == 0 {
		return nil
	}
	return c.gateway.receiveBudgets(ctx, budgets)
}

// sendFiles gives what a gateway counted before it stopped.
func (c *costs) sendFiles(ctx context.Context) error {
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(c.Snapshot), lastCosts)) // only a bad pattern fails
	var failures error
	for _, file := range files {
		failures = errors.Join(failures, c.sendFile(ctx, file))
	}
	return failures
}

func (c *costs) sendFile(ctx context.Context, file string) error {
	content, err := os.ReadFile(file) // #nosec G304 -- in the folder of the gateway
	if err != nil {
		return err
	}
	if _, err := c.send(ctx, content); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(file), err)
	}
	return os.Remove(file)
}

// send returns what every gateway spent of the budgets, if the report asks for it.
func (c *costs) send(ctx context.Context, content []byte) (budgets []byte, err error) {
	var report costsReport
	if err := json.Unmarshal(content, &report); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, costsTimeout)
	defer cancel()
	saved, err := c.client.ReportCosts(ctx, &syncpb.Costs{
		Cluster: c.Cluster, InstanceId: c.instance.id, Run: report.Run, Sequence: report.Sequence, Items: report.Items, Budgets: report.Budgets,
	})
	return saved.GetBudgets(), err
}

// counted is what the gateway says of its costs.
type counted struct {
	// answered is false for a gateway that is starting or stopping.
	answered bool
	// content is nil when nothing is new.
	content []byte
	version string
}

func (g *gateway) costs(ctx context.Context, known string) (counted, error) {
	response, err := g.send(ctx, http.MethodGet, "/costs?version="+url.QueryEscape(known), nil)
	if err != nil {
		return counted{}, nil //nolint:nilerr // see above
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return counted{answered: true}, nil
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, maxCostsBytes))
	return counted{answered: true, content: content, version: response.Header.Get("X-Version")}, err
}

// receiveBudgets gives the gateway what every one of them spent.
func (g *gateway) receiveBudgets(ctx context.Context, spent []byte) error {
	response, err := g.send(ctx, http.MethodPost, "/cost-budgets", spent)
	if err != nil {
		return nil //nolint:nilerr // it is stopping
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("the gateway does not read the budgets: %s", response.Status)
	}
	return nil
}
