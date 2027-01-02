package app_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agent "github.com/soaig-org/soaig-core/agent/app"
	"github.com/soaig-org/soaig-core/controlplane/app"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func request(t *testing.T, method, url string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(content)
}

// Nobody touches a key, from the first start to the first connection.
func TestFirstStart(t *testing.T) {
	keys, shared := filepath.Join(t.TempDir(), "keys"), t.TempDir()
	config := app.Config{
		DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: keys, AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0",
		JoinTokenFile: filepath.Join(shared, "token"),
	}
	addresses := make(chan net.Addr, 2)
	ctx, stop := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() {
		stopped <- app.Run(ctx, config, logger, func(admin, sync net.Addr) { addresses <- admin; addresses <- sync })
	}()
	var admin, sync string
	select {
	case address := <-addresses:
		admin, sync = "http://"+address.String(), (<-addresses).String()
	case err := <-stopped:
		t.Fatal(err)
	}

	state := t.TempDir()
	joined := make(chan error, 1)
	agentContext, stopAgent := context.WithCancel(t.Context())
	go func() {
		joined <- agent.Run(agentContext, agent.Config{
			ControlPlane: sync, TLSDir: "/nowhere", JoinTokenFile: config.JoinTokenFile, Snapshot: filepath.Join(state, "snapshot.json"),
			ControlSocket: filepath.Join(state, "none.sock"), ReportPeriod: time.Second, RetryPeriod: time.Second, RenewPeriod: time.Hour, LivePeriod: time.Second,
			MinBackoff: 10 * time.Millisecond, MaxBackoff: 100 * time.Millisecond, ConnectTimeout: 5 * time.Second,
		}, logger)
	}()
	var list string
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(list, `"name":"gateway-`); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the gateway is not there: %s", list)
		}
		_, list = request(t, http.MethodGet, admin+"/v1/data-planes")
	}
	stopAgent()
	if err := <-joined; err != nil {
		t.Error(err)
	}
	if info, err := os.Stat(config.JoinTokenFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", info, err)
	}
	stop()
	if err := <-stopped; err != nil {
		t.Error(err)
	}

	// The same database with an empty folder: the keys are lost, and not to be replaced.
	config.TLSDir = filepath.Join(t.TempDir(), "empty")
	if err := app.Run(t.Context(), config, logger, nil); err == nil || !strings.Contains(err.Error(), "Restore your copy") {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(config.TLSDir); !os.IsNotExist(err) {
		t.Errorf("got %v", err)
	}
}

type lines chan string

func (l lines) Write(line []byte) (int, error) {
	select {
	case l <- string(line):
	default:
	}
	return len(line), nil
}

func TestTokenFileThatCannotBeWritten(t *testing.T) {
	folder := filepath.Join(certificates(t), "control-plane")
	without := filepath.Join(certificates(t), "control-plane")
	if err := os.Remove(filepath.Join(without, "ca.key")); err != nil {
		t.Fatal(err)
	}
	for keys, want := range map[string]string{folder: "no such file", without: "no ca.key"} {
		config := app.Config{
			DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: keys, AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0",
			JoinTokenFile: "/nowhere/token",
		}
		log := make(lines, 100)
		ctx, stop := context.WithCancel(t.Context())
		stopped := make(chan error, 1)
		go func() { stopped <- app.Run(ctx, config, slog.New(slog.NewTextHandler(log, nil)), nil) }()
		for {
			select {
			case line := <-log:
				if !strings.Contains(line, want) {
					continue
				}
			case <-time.After(20 * time.Second):
				t.Errorf("%q is not reported", want)
			}
			break
		}
		stop()
		if err := <-stopped; err != nil {
			t.Error(err)
		}
	}
}
