// Package guard keeps the mistake of one task from stopping the whole control plane: a
// panic is logged, and only ends what made it.
package guard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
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

// Group holds the tasks that run beside the requests.
type Group struct {
	Logger *slog.Logger
	tasks  sync.WaitGroup
}

// Go starts a task that lasts until ctx ends, and starts it again when it panics.
func (g *Group) Go(ctx context.Context, name string, task func(context.Context)) {
	g.tasks.Go(func() { g.keep(ctx, name, task) })
}

// Wait returns once every task has ended.
func (g *Group) Wait() { g.tasks.Wait() }

func (g *Group) keep(ctx context.Context, name string, task func(context.Context)) {
	for ctx.Err() == nil {
		err := Call(g.Logger, name, func() error {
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
