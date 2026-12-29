// Command gateway-commands holds the commands of the image of the gateway: soaig-agent,
// which keeps the gateway in sync with the control plane, and soaigctl. They share most
// of their code, and one program weighs less than two. Its name says which one it is.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	agent "github.com/soaig-org/soaig-core/agent/app"
	cli "github.com/soaig-org/soaig-core/cli/app"
)

func main() { os.Exit(run()) }

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if filepath.Base(os.Args[0]) == "soaigctl" {
		return cli.Run(ctx, os.Args[1:], cli.Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv})
	}
	return runAgent(ctx)
}

func runAgent(ctx context.Context) int {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("component", "agent")
	config, err := agent.ConfigFromEnv(os.Getenv)
	if err != nil {
		logger.Error("invalid settings", "error", err)
		return 2
	}
	if err := agent.Run(ctx, config, logger); err != nil {
		logger.Error("agent failed", "error", err)
		return 1
	}
	return 0
}
