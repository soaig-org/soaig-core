// Command soaigctl manages Soaig from a terminal or a pipeline.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/soaig-org/soaig-core/cli/app"
)

func main() { os.Exit(run()) }

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return app.Run(ctx, os.Args[1:], app.Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv})
}
