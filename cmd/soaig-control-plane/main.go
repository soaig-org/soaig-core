// Command soaig-control-plane serves the Admin API and configures the data
// planes. With the argument "healthcheck", it probes a running instance, since
// its image has neither shell nor curl.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		err = healthcheck(ctx, config.AdminListen)
	} else {
		err = app.Run(ctx, config, logger, nil)
	}
	if err != nil {
		logger.Error("control plane failed", "error", err)
		return 1
	}
	return 0
}

func healthcheck(ctx context.Context, listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if host == "" || net.ParseIP(host).IsUnspecified() {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/readyz", nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the control plane answered %s", response.Status)
	}
	return nil
}
