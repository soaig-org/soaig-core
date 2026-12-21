// Package app is the agent that runs next to the gateway. It receives
// configuration snapshots from the control plane, verifies them, hands them to
// the gateway through a local file and reports its state. The gateway never
// waits for it.
package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

const (
	maxSnapshotBytes = 256 << 20
	reloadTimeout    = 30 * time.Second
)

// Config is read from the environment.
type Config struct {
	ControlPlane  string
	TLSDir        string
	Snapshot      string
	ControlSocket string

	// Set by tests; they have sensible defaults.
	ReportPeriod time.Duration
	MinBackoff   time.Duration
	MaxBackoff   time.Duration
}

// ConfigFromEnv reads the SOAIG_ variables.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	or := func(name, fallback string) string {
		if value := getenv(name); value != "" {
			return value
		}
		return fallback
	}
	c := Config{
		ControlPlane:  getenv("SOAIG_CONTROL_PLANE"),
		TLSDir:        or("SOAIG_TLS_DIR", "/etc/soaig/tls"),
		Snapshot:      or("SOAIG_SNAPSHOT", "/var/lib/soaig/snapshot.json"),
		ControlSocket: or("SOAIG_CONTROL_SOCKET", "/tmp/soaig/control.sock"),
		ReportPeriod:  10 * time.Second,
		MinBackoff:    time.Second,
		MaxBackoff:    10 * time.Second,
	}
	if c.ControlPlane == "" {
		return c, errors.New("SOAIG_CONTROL_PLANE is required, such as control-plane:8005")
	}
	return c, nil
}

type agent struct {
	Config
	logger  *slog.Logger
	key     ed25519.PublicKey
	gateway *http.Client
}

// Run connects to the control plane, and reconnects until ctx ends.
func Run(ctx context.Context, c Config, logger *slog.Logger) error {
	key, err := pki.LoadVerifyingKey(filepath.Join(c.TLSDir, pki.VerifyingFile))
	if err != nil {
		return fmt.Errorf("loading the snapshot key: %w", err)
	}
	tlsConfig, err := pki.ClientTLS(c.TLSDir)
	if err != nil {
		return fmt.Errorf("loading the TLS certificate: %w", err)
	}
	conn, err := grpc.NewClient(c.ControlPlane,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxSnapshotBytes)),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 20 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
	)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	a := &agent{Config: c, logger: logger, key: key, gateway: unixClient(c.ControlSocket)}
	client := syncpb.NewConfigSyncClient(conn)
	backoff := c.MinBackoff
	for {
		// The delays are the ones of this loop, not those of gRPC, which grow to
		// two minutes.
		conn.ResetConnectBackoff()
		connected, err := a.session(ctx, client)
		if ctx.Err() != nil {
			return nil
		}
		if connected {
			backoff = c.MinBackoff
		}
		// A random delay keeps a whole fleet from reconnecting at once.
		delay := rand.N(backoff) + time.Millisecond // #nosec G404 -- not a secret
		logger.Warn("disconnected from the control plane, the gateway keeps its configuration", "error", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		backoff = min(backoff*2, c.MaxBackoff)
	}
}

func unixClient(socket string) *http.Client {
	return &http.Client{
		Timeout: reloadTimeout,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}},
	}
}

// session runs one connection. It returns whether it was established.
func (a *agent) session(ctx context.Context, client syncpb.ConfigSyncClient) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := client.Connect(ctx)
	if err != nil {
		return false, err
	}
	var mu sync.Mutex // a stream accepts one sender at a time
	send := func(m *syncpb.AgentMessage) error {
		mu.Lock()
		defer mu.Unlock()
		return stream.Send(m)
	}

	status, version := a.status(ctx)
	if err := send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Hello{Hello: &syncpb.Hello{
		AgentVersion: internal.Version, SnapshotVersion: version,
	}}}); err != nil {
		return false, err
	}
	if _, err := stream.Header(); err != nil {
		return false, err
	}
	a.logger.Info("connected to the control plane", "address", a.ControlPlane, "snapshot", version)

	go func() {
		ticker := time.NewTicker(a.ReportPeriod)
		defer ticker.Stop()
		for {
			if status != nil {
				_ = send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Report{Report: &syncpb.Report{
					SentAt: timestamppb.Now(), SnapshotVersion: version, Status: status,
				}}})
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				status, version = a.status(ctx)
			}
		}
	}()

	for {
		message, err := stream.Recv()
		if err != nil {
			return true, err
		}
		snapshot := message.GetSnapshot()
		if snapshot == nil {
			continue // sent by a newer control plane
		}
		ack := &syncpb.Ack{Version: snapshot.GetVersion()}
		if err := a.apply(ctx, snapshot); err != nil {
			a.logger.Error("snapshot refused, the gateway keeps the previous one", "version", snapshot.GetVersion(), "error", err)
			ack.Error = err.Error()
		} else {
			a.logger.Info("snapshot applied", "version", snapshot.GetVersion())
		}
		if err := send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Ack{Ack: ack}}); err != nil {
			return true, err
		}
	}
}

// status reads the state of the gateway. The version is 0 when it does not
// answer or has no configuration, so that the control plane sends one.
func (a *agent) status(ctx context.Context) (body []byte, version uint64) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://gateway/status", nil)
	if err != nil {
		return nil, 0
	}
	response, err := a.gateway.Do(request)
	if err != nil {
		return nil, 0
	}
	defer func() { _ = response.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, 0
	}
	var document struct {
		Snapshot struct {
			Version uint64 `json:"version"`
		} `json:"snapshot"`
	}
	if json.Unmarshal(body, &document) != nil {
		return nil, 0
	}
	return body, document.Snapshot.Version
}

// apply verifies a snapshot, replaces the file of the gateway and asks for a
// reload. The previous file comes back when the gateway refuses the new one, so
// that a restart never loads a bad configuration.
func (a *agent) apply(ctx context.Context, s *syncpb.Snapshot) error {
	if !ed25519.Verify(a.key, s.GetBody(), s.GetSignature()) {
		return errors.New("the signature is not valid")
	}
	previous, err := os.ReadFile(a.Snapshot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeAtomic(a.Snapshot, s.GetBody()); err != nil {
		return err
	}
	err = a.reload(ctx)
	var refused *refusedError
	if errors.As(err, &refused) {
		if previous == nil {
			return errors.Join(err, os.Remove(a.Snapshot))
		}
		return errors.Join(err, writeAtomic(a.Snapshot, previous))
	}
	return err
}

type refusedError struct{ message string }

func (e *refusedError) Error() string { return "the gateway refused the snapshot: " + e.message }

// reload asks the gateway to load its file. The gateway may still be starting:
// it is retried for a while.
func (a *agent) reload(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://gateway/reload", nil)
		if err != nil {
			return err
		}
		response, err := a.gateway.Do(request)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
			return &refusedError{message: string(bytes.TrimSpace(body))}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the gateway does not answer: %w", err)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// writeAtomic never leaves a partial file, even after a power loss.
func writeAtomic(name string, content []byte) error {
	file, err := os.CreateTemp(filepath.Dir(name), ".snapshot-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), name)
}
