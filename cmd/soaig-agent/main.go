// Command soaig-agent keeps the gateway in sync with the control plane.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/soaig-org/soaig-core/agent/app"
)

func main() { os.Exit(run()) }

func run() int {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("component", "agent")
	config, err := app.ConfigFromEnv(os.Getenv)
	if err != nil {
		logger.Error("invalid settings", "error", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, config, logger); err != nil {
		logger.Error("agent failed", "error", err)
		return 1
	}
	return 0
}
