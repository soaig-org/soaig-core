// Package guard keeps the mistake of one task from stopping the whole control plane: a
// panic is logged, and only ends what made it.
package guard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"
)

// restartDelay keeps a task that always panics from filling the logs.
const restartDelay = 10 * time.Second

// ErrPanic is returned in place of a panic, whose details are in the logs only.
var ErrPanic = errors.New("unexpected panic")

// Call runs a function, and returns ErrPanic when it panics.
func Call(logger *slog.Logger, name string, run func() error) (err error) {
	defer func() {
		if reason := recover(); reason != nil {
			logger.Error("unexpected panic", "task", name, "panic", fmt.Sprint(reason), "stack", string(debug.Stack()))
			err = ErrPanic
		}
	}()
	return run()
}

// Keep runs a task that lasts until ctx ends, and starts it again when it panics.
func Keep(ctx context.Context, logger *slog.Logger, name string, task func(context.Context)) {
	for ctx.Err() == nil {
		err := Call(logger, name, func() error {
			task(ctx)
			return nil
		})
		if err == nil {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(restartDelay):
		}
	}
}
