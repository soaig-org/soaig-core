// Command soaig-control-plane serves the Admin API and configures the data
// planes. With the argument "healthcheck", it probes a running instance, since
// its image has neither shell nor curl. With "admin-link", it writes the link that
// creates the first administrator.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/soaig-org/soaig-core/controlplane/app"
)

func main() { os.Exit(run()) }

func run() int {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	config, err := app.ConfigFromEnv(os.Getenv)
	if err != nil {
		logger.Error("invalid settings", "error", err)
		return 2
	}
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	switch command {
	case "healthcheck":
		err = app.Healthcheck(ctx, config.AdminListen)
	case "admin-link":
		err = app.AdminLink(ctx, config, os.Stdout)
	default:
		err = app.Run(ctx, config, logger, nil)
	}
	if err != nil {
		logger.Error("control plane failed", "error", err)
		return 1
	}
	return 0
}
