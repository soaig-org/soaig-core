package app

import (
	"context"
	"log/slog"
	"time"
)

// retentionPeriod is often enough for a setting in days.
const retentionPeriod = 24 * time.Hour

// retention deletes what the audit log no longer has to keep.
type retention struct {
	store interface {
		ForgetAudit(context.Context, time.Duration) (int64, error)
	}
	age    time.Duration
	logger *slog.Logger
}

func (r retention) run(ctx context.Context) {
	for {
		deleted, err := r.store.ForgetAudit(ctx, r.age)
		if err != nil && ctx.Err() == nil {
			r.logger.ErrorContext(ctx, "the old entries of the audit log were not deleted", "error", err)
		}
		if deleted > 0 {
			r.logger.InfoContext(ctx, "old entries of the audit log deleted", "count", deleted)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retentionPeriod):
		}
	}
}
