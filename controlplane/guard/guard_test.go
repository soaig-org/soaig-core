package guard_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/guard"
)

func TestCall(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	failure := errors.New("down")
	if err := guard.Call(logger, "emails", func() error { return failure }); !errors.Is(err, failure) || logs.Len() > 0 {
		t.Errorf("got %v, logs %q", err, logs.String())
	}
	err := guard.Call(logger, "emails", func() error { panic("a mistake") })
	if !errors.Is(err, guard.ErrPanic) {
		t.Errorf("got %v", err)
	}
	for _, expected := range []string{"task=emails", `panic="a mistake"`, "guard_test.go"} {
		if !strings.Contains(logs.String(), expected) {
			t.Errorf("%q is not in %q", expected, logs.String())
		}
	}
}

func TestATaskThatPanicsStartsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		starts := 0
		begin := time.Now()
		tasks := guard.Group{Logger: slog.New(slog.DiscardHandler)}
		tasks.Go(t.Context(), "emails", func(context.Context) {
			if starts++; starts < 3 {
				panic("a mistake")
			}
		})
		tasks.Wait()
		if waited := time.Since(begin); starts != 3 || waited != 20*time.Second {
			t.Errorf("%d starts in %v", starts, waited)
		}
	})
}

func TestATaskThatPanicsStopsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		starts := 0
		tasks := guard.Group{Logger: slog.New(slog.DiscardHandler)}
		tasks.Go(ctx, "emails", func(context.Context) {
			starts++
			stop()
			panic("a mistake")
		})
		tasks.Wait()
		if starts != 1 {
			t.Errorf("%d starts", starts)
		}
	})
}

func TestWaitForTheTasks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		tasks := guard.Group{Logger: slog.New(slog.DiscardHandler)}
		ended := false
		tasks.Go(ctx, "emails", func(ctx context.Context) {
			<-ctx.Done()
			time.Sleep(time.Second) // it finishes its work
			ended = true
		})
		synctest.Wait() // the task has begun
		stop()
		if tasks.Wait(); !ended {
			t.Error("the task still runs")
		}
	})
}
