// Command soaig-waf inspects the requests that the plugin waf of the gateway gives it.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/soaig-org/soaig-core/waf"
)

func main() { os.Exit(run()) }

func run() int {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("component", "waf")
	if len(os.Args) != 2 {
		logger.Error("usage: soaig-waf SOCKET")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := waf.Run(ctx, os.Args[1], logger); err != nil {
		logger.Error("engine failed", "error", err)
		return 1
	}
	return 0
}
