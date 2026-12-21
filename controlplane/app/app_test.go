package app_test

import (
	"bytes"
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

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/soaig-org/soaig-core/controlplane/app"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

const token = "test-token-test-token-test-token"

var logger = slog.New(slog.NewTextHandler(io.Discard, nil))

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestConfigFromEnv(t *testing.T) {
	c, err := app.ConfigFromEnv(environment(map[string]string{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_ADMIN_LISTEN": ":9"}))
	want := app.Config{DatabaseURL: "postgres://x", AdminToken: token, AdminListen: ":9", SyncListen: ":8005", TLSDir: "/etc/soaig/tls", PortalDir: "/usr/share/soaig/portal"}
	if err != nil || c != want {
		t.Errorf("%+v, %v", c, err)
	}
	for _, values := range []map[string]string{
		{"SOAIG_ADMIN_TOKEN": token},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": "short"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_PORTAL": "yes"},
	} {
		if _, err := app.ConfigFromEnv(environment(values)); err == nil {
			t.Errorf("%v is accepted", values)
		}
	}
}

func TestPortalCanBeTurnedOff(t *testing.T) {
	c, err := app.ConfigFromEnv(environment(map[string]string{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_PORTAL": "off"}))
	if err != nil || c.PortalDir != "" {
		t.Errorf("%+v, %v", c, err)
	}
}

func certificates(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := pki.Generate(dir, []string{"127.0.0.1"}, []string{"node"}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRun(t *testing.T) {
	dir := certificates(t)
	portalDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(portalDir, "index.html"), []byte("the portal"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := app.Config{
		DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: filepath.Join(dir, "control-plane"),
		AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0", PortalDir: portalDir,
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	addresses := make(chan net.Addr, 2)
	stopped := make(chan error, 1)
	go func() {
		stopped <- app.Run(ctx, config, logger, func(admin, sync net.Addr) { addresses <- admin; addresses <- sync })
	}()
	var admin, sync net.Addr
	select {
	case admin = <-addresses:
		sync = <-addresses
	case err := <-stopped:
		t.Fatal(err)
	}

	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+admin.String()+"/v1/workspaces/default/services", bytes.NewBufferString(`{"name":"s","host":"a.b"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Errorf("got %s", response.Status)
	}

	request, _ = http.NewRequestWithContext(ctx, http.MethodGet, "http://"+admin.String()+"/", nil)
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(page) != "the portal" {
		t.Errorf("got %s %s", response.Status, page)
	}

	tlsConfig, err := pki.ClientTLS(filepath.Join(dir, "node"))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(sync.String(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	stream, err := syncpb.NewConfigSyncClient(conn).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Hello{Hello: &syncpb.Hello{}}}); err != nil {
		t.Fatal(err)
	}
	for { // the snapshot with the service may be the second one
		message, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(message.GetSnapshot().GetBody()), "a.b") {
			break
		}
	}

	stop()
	select {
	case err := <-stopped:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(15 * time.Second):
		t.Error("an open stream prevents the shutdown")
	}
}

func TestRunWithoutTheFilesOfThePortal(t *testing.T) {
	for _, portalDir := range []string{"", t.TempDir()} {
		config := app.Config{
			DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: filepath.Join(certificates(t), "control-plane"),
			AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0", PortalDir: portalDir,
		}
		ctx, stop := context.WithCancel(t.Context())
		if err := app.Run(ctx, config, logger, func(_, _ net.Addr) { stop() }); err != nil {
			t.Error(err)
		}
	}
}

func TestRunRefusesBadSettings(t *testing.T) {
	dir := filepath.Join(certificates(t), "control-plane")
	valid := app.Config{DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: dir, AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0"}
	without := func(file string) string {
		copied := t.TempDir()
		if err := os.CopyFS(copied, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(copied, file)); err != nil {
			t.Fatal(err)
		}
		return copied
	}
	broken := t.TempDir()
	if err := os.MkdirAll(filepath.Join(broken, "x", "plugin.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*app.Config){
		"signing key":  func(c *app.Config) { c.TLSDir = without(pki.SigningFile) },
		"certificate":  func(c *app.Config) { c.TLSDir = without(pki.CertFile) },
		"database":     func(c *app.Config) { c.DatabaseURL = "postgres://a:b@127.0.0.1:1/c" },
		"admin listen": func(c *app.Config) { c.AdminListen = "nowhere:x" },
		"sync listen":  func(c *app.Config) { c.SyncListen = "nowhere:x" },
		"plugins":      func(c *app.Config) { c.PluginsDir = broken },
	} {
		config := valid
		change(&config)
		if err := app.Run(t.Context(), config, logger, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
