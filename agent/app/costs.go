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
}

// costs carries the counts of the calls that have a price to the control plane, one
// report at a time: a report must never overtake another.
type costs struct {
	*agent
	client syncpb.ConfigSyncClient
	// known is the version of the last counts that the control plane saved.
	known  string
	failed bool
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
		}
		select {
		case <-ctx.Done():
			return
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
	content, version, err := c.gateway.costs(ctx, c.known)
	if err != nil || content == nil {
		return err
	}
	if err := c.send(ctx, content); err != nil {
		return err
	}
	c.known = version
	return nil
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
	if err := c.send(ctx, content); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(file), err)
	}
	return os.Remove(file)
}

func (c *costs) send(ctx context.Context, content []byte) error {
	var report costsReport
	if err := json.Unmarshal(content, &report); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, costsTimeout)
	defer cancel()
	_, err := c.client.ReportCosts(ctx, &syncpb.Costs{
		Cluster: c.Cluster, InstanceId: c.instance.id, Run: report.Run, Sequence: report.Sequence, Items: report.Items,
	})
	return err
}

// costs returns what the gateway counted and its version, or nothing when it is known.
// A gateway that is starting or stopping has nothing to say either.
func (g *gateway) costs(ctx context.Context, known string) (content []byte, version string, err error) {
	response, err := g.send(ctx, http.MethodGet, "/costs?version="+url.QueryEscape(known))
	if err != nil {
		return nil, "", nil //nolint:nilerr // see above
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, "", nil
	}
	content, err = io.ReadAll(io.LimitReader(response.Body, maxCostsBytes))
	return content, response.Header.Get("X-Version"), err
}
