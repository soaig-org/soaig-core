package app_test

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/soaig-org/soaig-core/agent/app"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/settings"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

var logger = slog.New(slog.NewTextHandler(io.Discard, nil))

// gateway plays nginx: it keeps the new snapshot if it is good.
type gateway struct {
	mu       sync.Mutex
	snapshot string
	version  uint64
	broken   func(http.ResponseWriter) // answers instead of the gateway
	costs    http.HandlerFunc
	budgets  http.HandlerFunc
	live     http.HandlerFunc
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.broken != nil {
		g.broken(w)
		return
	}
	if r.URL.Path == "/costs" {
		if g.costs == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		g.costs(w, r)
		return
	}
	if r.URL.Path == "/cost-budgets" {
		g.budgets(w, r)
		return
	}
	if r.URL.Path == "/live" {
		g.live(w, r)
		return
	}
	if r.URL.Path == "/reload" {
		content, _ := os.ReadFile(g.snapshot + ".next")
		var document struct{ Version uint64 }
		if json.Unmarshal(content, &document) != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, "bad snapshot")
			return
		}
		_ = os.Rename(g.snapshot+".next", g.snapshot)
		g.version = document.Version
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"snapshot": map[string]any{"version": g.version}})
}

// controlPlane hands each connection to the test.
type controlPlane struct {
	syncpb.UnimplementedConfigSyncServer
	connections chan connection
	costs       chan *syncpb.Costs
	refusals    atomic.Int32
	packages    sync.Map // by hash
	// renewal answers the requests of certificates. Without it, they are not implemented.
	renewal   func([]byte) (*syncpb.RenewedCertificate, error)
	renewals  atomic.Int32
	downloads atomic.Int32
	// membership answers the tokens. Without it, they are not implemented.
	membership func(*syncpb.JoinRequest) (*syncpb.Membership, error)
}

type connection struct {
	stream grpc.BidiStreamingServer[syncpb.AgentMessage, syncpb.ControlMessage]
	done   chan struct{}
}

func (c *controlPlane) Connect(stream grpc.BidiStreamingServer[syncpb.AgentMessage, syncpb.ControlMessage]) error {
	current := connection{stream: stream, done: make(chan struct{})}
	c.connections <- current
	select {
	case <-current.done:
	case <-stream.Context().Done():
	}
	return nil
}

type fixture struct {
	config  app.Config
	key     pki.SigningKeys
	plane   *controlPlane
	gateway *gateway
}

func setup(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	if err := pki.Generate(dir, []string{"127.0.0.1"}, []string{"node"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	key, err := pki.LoadSigningKeys(filepath.Join(dir, "control-plane", pki.SigningFile))
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig, err := controlPlaneTLS(filepath.Join(dir, "control-plane"))
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	plane := &controlPlane{connections: make(chan connection, 10), costs: make(chan *syncpb.Costs, 10)}
	rpc := grpc.NewServer(grpc.Creds(credentials.NewTLS(tlsConfig)))
	syncpb.RegisterConfigSyncServer(rpc, plane)
	go func() { _ = rpc.Serve(listener) }()
	t.Cleanup(rpc.Stop)

	return fixture{
		key: key, plane: plane, gateway: &gateway{snapshot: filepath.Join(dir, "snapshot.json")},
		config: app.Config{
			ControlPlane: listener.Addr().String(), TLSDir: filepath.Join(dir, "node"),
			Snapshot: filepath.Join(dir, "snapshot.json"), ControlSocket: filepath.Join(dir, "control.sock"),
			ReportPeriod: 20 * time.Millisecond, RenewPeriod: 20 * time.Millisecond, LivePeriod: 20 * time.Millisecond, RetryPeriod: 20 * time.Millisecond, MinBackoff: time.Millisecond, MaxBackoff: 10 * time.Millisecond,
			ConnectTimeout: 5 * time.Second,
			Settings:       []settings.Setting{{Name: "SOAIG_WORKERS", Value: "4", Changed: true}},
		},
	}
}

func (f fixture) startGateway(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("unix", f.config.ControlSocket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: f.gateway, ReadHeaderTimeout: time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
}

func (f fixture) startAgent(t *testing.T) {
	t.Helper()
	f.startAgentWith(t, logger)
}

func (f fixture) startAgentWith(t *testing.T, logger *slog.Logger) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx, f.config, logger) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

func (f fixture) accept(t *testing.T) connection {
	t.Helper()
	select {
	case c := <-f.plane.connections:
		return c
	case <-time.After(10 * time.Second):
		t.Fatal("the agent does not connect")
		return connection{}
	}
}

func (c connection) next(t *testing.T) *syncpb.AgentMessage {
	t.Helper()
	message, err := c.stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func (c connection) hello(t *testing.T) *syncpb.Hello {
	t.Helper()
	hello := c.next(t).GetHello()
	if hello == nil {
		t.Fatal("the first message is not hello")
	}
	return hello
}

// push sends a snapshot and returns the acknowledgement.
func (c connection) push(t *testing.T, body string, key pki.SigningKeys) *syncpb.Ack {
	t.Helper()
	c.sendSnapshot(t, body, key)
	return c.ack(t)
}

func (c connection) sendSnapshot(t *testing.T, body string, key pki.SigningKeys) {
	t.Helper()
	snapshot := &syncpb.Snapshot{Version: 9, Body: []byte(body), Signature: key.Sign([]byte(body))}
	if err := c.stream.Send(&syncpb.ControlMessage{Message: &syncpb.ControlMessage_Snapshot{Snapshot: snapshot}}); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) file(t *testing.T) string {
	t.Helper()
	content, err := os.ReadFile(f.config.Snapshot)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(content)
}

func TestSnapshots(t *testing.T) {
	f := setup(t)
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	if got := c.hello(t); got.GetSnapshotVersion() != 0 || got.GetAgentVersion() == "" || string(got.GetSettings()) != `[{"name":"SOAIG_WORKERS","value":"4","changed":true,"hidden":false}]` || got.GetReportPeriod().AsDuration() != f.config.ReportPeriod {
		t.Errorf("%v", got)
	}

	// A refused snapshot leaves nothing behind.
	if ack := c.push(t, "broken", f.key); !strings.Contains(ack.GetError(), "bad snapshot") || f.file(t) != "" {
		t.Errorf("%v, file %q", ack, f.file(t))
	}
	const valid = `{"version":9}`
	if ack := c.push(t, valid, f.key); ack.GetError() != "" || ack.GetVersion() != 9 || f.file(t) != valid {
		t.Errorf("%v, file %q", ack, f.file(t))
	}
	// The previous file comes back.
	if ack := c.push(t, "broken", f.key); ack.GetError() == "" || f.file(t) != valid {
		t.Errorf("%v, file %q", ack, f.file(t))
	}
	_, forged, _ := ed25519.GenerateKey(nil)
	if ack := c.push(t, `{"version":10}`, pki.SigningKeys{forged}); !strings.Contains(ack.GetError(), "signature") || f.file(t) != valid {
		t.Errorf("%v, file %q", ack, f.file(t))
	}
	// Messages of a newer control plane are ignored.
	if err := c.stream.Send(&syncpb.ControlMessage{}); err != nil {
		t.Fatal(err)
	}

	for {
		if report := c.next(t).GetReport(); report.GetSnapshotVersion() == 9 {
			if !strings.Contains(string(report.GetStatus()), `"version":9`) {
				t.Errorf("%s", report.GetStatus())
			}
			break
		}
	}

	// After a disconnection, the agent says what it already has.
	close(c.done)
	if got := f.accept(t).hello(t); got.GetSnapshotVersion() != 9 {
		t.Errorf("%v", got)
	}
}

// ack returns the next acknowledgement.
func (c connection) ack(t *testing.T) *syncpb.Ack {
	t.Helper()
	for {
		if ack := c.next(t).GetAck(); ack != nil {
			return ack
		}
	}
}

func (g *gateway) breakWith(broken func(http.ResponseWriter)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.broken = broken
}

func answerWith(status int) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { w.WriteHeader(status) }
}

// The control plane sends a snapshot once: the agent must not give up on it.
func TestPassingFailuresAreRetried(t *testing.T) {
	f := setup(t)
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	const first, second = `{"version":9}`, `{"version":10}`
	if ack := c.push(t, first, f.key); ack.GetError() != "" {
		t.Fatal(ack)
	}

	f.gateway.breakWith(answerWith(http.StatusServiceUnavailable))
	if ack := c.push(t, second, f.key); ack.GetError() == "" {
		t.Error("the failure is not reported")
	}
	if ack := c.ack(t); ack.GetError() == "" {
		t.Error("the second failure is not reported")
	}
	f.gateway.breakWith(nil)
	for c.ack(t).GetError() != "" {
	}
	if f.file(t) != second {
		t.Errorf("file %q", f.file(t))
	}

	// Refused after all: what the gateway runs comes back, and it is over.
	f.gateway.breakWith(answerWith(http.StatusServiceUnavailable))
	c.push(t, first, f.key)
	f.gateway.breakWith(answerWith(http.StatusUnprocessableEntity))
	for !strings.Contains(c.ack(t).GetError(), "refused") {
	}
	if f.file(t) != second {
		t.Errorf("file %q", f.file(t))
	}
	f.gateway.breakWith(nil)
	for range 5 { // reports, over several retry periods
		if ack := c.next(t).GetAck(); ack != nil {
			t.Errorf("tried again: %v", ack)
		}
	}
}

// Whatever stops the gateway before it accepts a snapshot, it starts again with the last good one.
func TestTheFileWaitsForTheGateway(t *testing.T) {
	f := setup(t)
	const running = `{"version":9}`
	if err := os.WriteFile(f.config.Snapshot, []byte(running), 0o600); err != nil {
		t.Fatal(err)
	}
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	c.sendSnapshot(t, "broken", f.key)
	f.waitForCandidate(t)
	if got := f.file(t); got != running {
		t.Errorf("a gateway that starts now finds %q", got)
	}
	f.startGateway(t)
	if ack := c.ack(t); !strings.Contains(ack.GetError(), "bad snapshot") || f.file(t) != running {
		t.Errorf("%v, file %q", ack, f.file(t))
	}
	if _, err := os.Stat(f.config.Snapshot + ".next"); !os.IsNotExist(err) {
		t.Errorf("the refused snapshot is still there: %v", err)
	}
}

func (f fixture) waitForCandidate(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(f.config.Snapshot + ".next"); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent does not write the snapshot")
		}
	}
}

func TestGatewayStartsAfterTheAgent(t *testing.T) {
	f := setup(t)
	f.startAgent(t)
	c := f.accept(t)
	if got := c.hello(t).GetSnapshotVersion(); got != 0 {
		t.Errorf("got %d", got)
	}
	time.AfterFunc(300*time.Millisecond, func() { f.startGateway(t) })
	if ack := c.push(t, `{"version":9}`, f.key); ack.GetError() != "" {
		t.Error(ack)
	}
}

func TestUnreadableStatus(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"not JSON": func(w http.ResponseWriter) { _, _ = io.WriteString(w, "<html>") },
		"cut short": func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "{")
		},
	} {
		f := setup(t)
		f.gateway.version, f.gateway.broken = 9, answer
		f.startGateway(t)
		f.startAgent(t)
		// Version 0 asks the control plane for a snapshot.
		if got := f.accept(t).hello(t).GetSnapshotVersion(); got != 0 {
			t.Errorf("%s: got %d", name, got)
		}
	}
}

// The cleanup of startAgent checks that the agent stops at once.
func TestStopWhileTheGatewayIsDown(t *testing.T) {
	f := setup(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	c.sendSnapshot(t, `{"version":9}`, f.key)
	f.waitForCandidate(t)
}

func TestUnwritableFolder(t *testing.T) {
	f := setup(t)
	f.config.Snapshot = filepath.Join(t.TempDir(), "none", "snapshot.json")
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	if ack := c.push(t, `{"version":9}`, f.key); ack.GetError() == "" {
		t.Error("the failure is not reported")
	}
	if err := os.MkdirAll(f.config.Snapshot+".next", 0o755); err != nil {
		t.Fatal(err)
	}
	if ack := c.push(t, `{"version":9}`, f.key); ack.GetError() == "" {
		t.Error("the failure is not reported")
	}
}

// In a pod, the token replaces the certificate and is read again each time.
func TestCertificateLifetime(t *testing.T) {
	f := setup(t)
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	c.push(t, `{"version":1}`, f.key)
	lifetime := func() (start, end *timestamppb.Timestamp) {
		for {
			if report := c.next(t).GetReport(); report != nil {
				return report.GetCertificateStartsAt(), report.GetCertificateExpiresAt()
			}
		}
	}
	if start, end := lifetime(); end.AsTime().Sub(start.AsTime()).Round(time.Hour) != pki.DefaultLifetime || time.Since(start.AsTime()) > time.Hour {
		t.Errorf("from %s to %s", start.AsTime(), end.AsTime())
	}
	// In the middle of a replacement, nothing is said.
	if err := os.Remove(filepath.Join(f.config.TLSDir, pki.KeyFile)); err != nil {
		t.Fatal(err)
	}
	for _, end := lifetime(); end != nil; {
		_, end = lifetime()
	}
	close(c.done)
}

func TestPodToken(t *testing.T) {
	f := setup(t)
	for _, file := range []string{pki.CertFile, pki.KeyFile} {
		if err := os.Remove(filepath.Join(f.config.TLSDir, file)); err != nil {
			t.Fatal(err)
		}
	}
	f.config.TokenFile = filepath.Join(t.TempDir(), "token")
	// Like Kubernetes, replaces the file at once: the agent never reads half of it.
	write := func(token string) {
		next := f.config.TokenFile + ".next"
		if err := errors.Join(os.WriteFile(next, []byte(token+"\n"), 0o600), os.Rename(next, f.config.TokenFile)); err != nil {
			t.Fatal(err)
		}
	}
	f.startAgent(t) // the token comes late
	for _, token := range []string{"first", "renewed"} {
		write(token)
		c := f.accept(t)
		got := metadata.ValueFromIncomingContext(c.stream.Context(), "authorization")
		if len(got) != 1 || got[0] != "Bearer "+token {
			t.Errorf("got %q", got)
		}
		if token == "first" {
			write("renewed")
		}
		close(c.done)
	}
}

func TestUnreachableControlPlane(t *testing.T) {
	f := setup(t)
	f.config.ControlPlane = "127.0.0.1:1"
	f.startAgent(t)
	time.Sleep(50 * time.Millisecond) // a few attempts; the cleanup checks a clean stop
}

// silentFirst accepts the first connection and never answers it, as the address
// of a stopped control plane does. It relays the next ones to target.
func silentFirst(t *testing.T, target string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		silent, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = silent.Close() }()
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				return
			}
			go func() { _, _ = io.Copy(server, client); _ = server.Close() }()
			go func() { _, _ = io.Copy(client, server); _ = client.Close() }()
		}
	}()
	return listener.Addr().String()
}

func TestSilentControlPlane(t *testing.T) {
	f := setup(t)
	f.config.ControlPlane = silentFirst(t, f.config.ControlPlane)
	f.config.ConnectTimeout = 100 * time.Millisecond
	f.startGateway(t)
	f.startAgent(t)
	f.accept(t).hello(t)
}

func TestReportPeriod(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"1s": time.Second, "30s": 30 * time.Second, "1m": time.Minute,
		"0s": 0, "61s": 0, "-5s": 0, "1500ms": 0, "5": 0, "often": 0,
	} {
		c, err := app.ConfigFromEnv(func(name string) string {
			return map[string]string{"SOAIG_CONTROL_PLANE": "cp:8005", "SOAIG_REPORT_PERIOD": value}[name]
		})
		if c.ReportPeriod != want || (err == nil) != (want != 0) {
			t.Errorf("%s: %v, %v", value, c.ReportPeriod, err)
		}
	}
}

func TestSettings(t *testing.T) {
	c, err := app.ConfigFromEnv(func(name string) string {
		return map[string]string{"SOAIG_CONTROL_PLANE": "cp:8005", "SOAIG_TLS_DIR": "/tls"}[name]
	})
	if err != nil || c.TLSDir != "/tls" || c.Snapshot != "/var/lib/soaig/snapshot.json" || c.ReportPeriod != 5*time.Second || c.ConnectTimeout == 0 {
		t.Errorf("%+v, %v", c, err)
	}
	for value, want := range map[string]bool{"": false, "bundled,installed": false, "bundled, uploaded": true, "uploaded-files": false} {
		c, err := app.ConfigFromEnv(func(name string) string {
			return map[string]string{"SOAIG_CONTROL_PLANE": "cp:8005", "SOAIG_PLUGINS": value}[name]
		})
		if err != nil || c.AcceptsUploads != want {
			t.Errorf("SOAIG_PLUGINS=%q: %v, %v", value, c.AcceptsUploads, err)
		}
	}
	if _, err := app.ConfigFromEnv(func(string) string { return "" }); err == nil {
		t.Error("SOAIG_CONTROL_PLANE must be required")
	}
	if _, err := app.ConfigFromEnv(func(name string) string {
		return map[string]string{"SOAIG_CONTROL_PLANE": "cp:8005", "SOAIG_MARKETPLACE_KEYS": "none"}[name]
	}); err == nil {
		t.Error("a missing key of a marketplace is accepted")
	}

	f := setup(t)
	bad := f.config
	bad.ControlPlane = "\x00"
	if err := app.Run(t.Context(), bad, logger); err == nil {
		t.Error("an invalid address is accepted")
	}
	for _, file := range []string{pki.CertFile, pki.VerifyingFile} {
		if err := os.Remove(filepath.Join(f.config.TLSDir, file)); err != nil {
			t.Fatal(err)
		}
		if err := app.Run(t.Context(), f.config, logger); err == nil {
			t.Errorf("a missing %s is accepted", file)
		}
	}
}

func TestClusterIdentity(t *testing.T) {
	f := setup(t)
	f.startGateway(t)
	connect := func(cluster string, push bool) *syncpb.Hello {
		t.Helper()
		ctx, stop := context.WithCancel(t.Context())
		config := f.config
		config.Cluster = cluster
		done := make(chan error, 1)
		go func() { done <- app.Run(ctx, config, logger) }()
		c := f.accept(t)
		hello := c.hello(t)
		if push {
			if ack := c.push(t, `{"version":9}`, f.key); ack.GetError() != "" {
				t.Error(ack.GetError())
			}
		}
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
		return hello
	}
	first := connect("payments", true)
	if first.GetCluster() != "payments" || first.GetInstanceId() == "" {
		t.Errorf("%+v", first)
	}
	if again := connect("payments", false); again.GetInstanceId() != first.GetInstanceId() || again.GetSnapshotVersion() != 9 {
		t.Errorf("after a restart: %+v", again)
	}
	// The snapshot on disk belongs to another cluster: it must be replaced even if
	// its version is the current one.
	for range 2 {
		if moved := connect("orders", false); moved.GetInstanceId() != first.GetInstanceId() || moved.GetSnapshotVersion() != 0 {
			t.Errorf("in another cluster: %+v", moved)
		}
	}
	connect("orders", true)
	if settled := connect("orders", false); settled.GetSnapshotVersion() != 9 {
		t.Errorf("after its snapshot: %+v", settled)
	}
}

func TestUnreadableIdentity(t *testing.T) {
	f := setup(t)
	if err := os.Mkdir(filepath.Join(filepath.Dir(f.config.Snapshot), "instance"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := app.Run(t.Context(), f.config, logger); err == nil {
		t.Error("no error")
	}
}

// controlPlaneTLS is what a control plane serves with this folder.
func controlPlaneTLS(dir string) (*tls.Config, error) {
	c, err := pki.LoadControlPlane(dir)
	if err != nil {
		return nil, err
	}
	return c.TLS()
}
