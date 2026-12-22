package waf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"
)

// SettingsHeader holds the Settings of the route, in JSON.
const SettingsHeader = "Soaig-Settings"

// The plugin sends at most 1 MiB of body, and nginx accepts less headers than that.
const maxMessage = 2 << 20

// A log line has to stay readable, and the first rules are enough to understand.
const maxRules = 10

// Run answers the plugin on a Unix socket until the context ends.
func Run(ctx context.Context, socket string, logger *slog.Logger) error {
	// The gateway may have killed the previous process, which then left its socket.
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove the old socket: %w", err)
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("open the socket: %w", err)
	}
	server := &http.Server{Handler: Handler(logger), ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	logger.Info("ready", "socket", socket)
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

// Handler inspects the request that it receives as a body, and answers a Verdict.
func Handler(logger *slog.Logger) http.Handler {
	// The compiled rules take most of the memory, and most gateways have no WAF.
	engine := sync.OnceValues(NewEngine)
	// An inspection only computes: more of them at once would all be slower.
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request, settings, err := read(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !enter(r.Context(), slots, settings) {
			http.Error(w, "too many requests to inspect", http.StatusServiceUnavailable)
			return
		}
		defer func() { <-slots }()
		verdict, err := inspect(engine, request, settings)
		if err != nil {
			logger.Error("inspection failed", "error", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(verdict)
	})
}

// enter waits for a slot during half of the timeout at most. An inspection that starts
// later could end after the gateway gave up, and only delay the ones that follow.
func enter(ctx context.Context, slots chan<- struct{}, settings Settings) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(settings.Timeout)*time.Millisecond/2)
	defer cancel()
	select {
	case slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func inspect(engine func() (*Engine, error), request *Request, settings Settings) (Verdict, error) {
	ready, err := engine()
	if err != nil {
		return Verdict{}, err
	}
	verdict, err := ready.Inspect(request, settings)
	verdict.Rules = verdict.Rules[:min(len(verdict.Rules), maxRules)]
	return verdict, err
}

func read(w http.ResponseWriter, r *http.Request) (*Request, Settings, error) {
	var settings Settings
	if err := json.Unmarshal([]byte(r.Header.Get(SettingsHeader)), &settings); err != nil {
		return nil, settings, fmt.Errorf("read the settings: %w", err)
	}
	message, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMessage))
	if err != nil {
		return nil, settings, fmt.Errorf("read the request: %w", err)
	}
	request, err := ParseRequest(message)
	return request, settings, err
}
