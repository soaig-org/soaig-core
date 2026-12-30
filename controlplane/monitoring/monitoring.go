// Package monitoring finds the problems of a fleet with fixed rules: gateways that fall,
// services that fail, attacks, quotas. It only reads what the gateways reported and what
// the control plane saw. People, Prometheus and agents read the result.
package monitoring

import (
	"context"
	"log/slog"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// period does not follow the one of the reports: the state of the fleet also changes when they stop.
const period = 10 * time.Second

// Store keeps the problems.
type Store interface {
	SaveProblems(context.Context, []store.FoundProblem) error
}

// Monitor looks for problems again and again.
type Monitor struct {
	// Observe tells what the fleet looks like now.
	Observe func(context.Context) (Observation, error)
	Store   Store
	Logger  *slog.Logger
	// Period is the delay between two passes, 10 seconds by default.
	Period time.Duration
}

// Run works until ctx ends. A pass that fails changes nothing: the next one catches up.
func (m Monitor) Run(ctx context.Context) {
	if m.Period == 0 {
		m.Period = period
	}
	ticker := time.NewTicker(m.Period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := m.pass(ctx); err != nil && ctx.Err() == nil {
				m.Logger.Error("cannot look for problems", "error", err)
			}
		}
	}
}

func (m Monitor) pass(ctx context.Context) error {
	observation, err := m.Observe(ctx)
	if err != nil {
		return err
	}
	return m.Store.SaveProblems(ctx, Detect(observation))
}
