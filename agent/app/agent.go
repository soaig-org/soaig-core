// Package app is the agent that runs next to the gateway. It receives
// configuration snapshots from the control plane, verifies them, hands them to
// the gateway through a local file and reports its state. The gateway never
// waits for it.
package app

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"path/filepath"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

const maxSnapshotBytes = 256 << 20

type agent struct {
	Config
	logger  *slog.Logger
	key     ed25519.PublicKey
	gateway *gateway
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

	a := &agent{Config: c, logger: logger, key: key, gateway: newGateway(c.ControlSocket)}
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
