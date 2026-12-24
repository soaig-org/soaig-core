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
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

const (
	maxSnapshotBytes = 256 << 20
	// Spreads the agents over the instances that the DNS name gives.
	anyControlPlane = `{"loadBalancingConfig":[{"pick_first":{"shuffleAddressList":true}}]}`
)

type agent struct {
	Config
	logger   *slog.Logger
	client   syncpb.ConfigSyncClient
	key      ed25519.PublicKey
	gateway  *gateway
	instance instance
	// restore puts back the last file that the gateway loaded, while a newer one
	// waits for another attempt.
	restore func() error
}

// dial prepares the connection. The agent proves who it is with the token of its
// pod if it has one, or else with a certificate.
func dial(c Config) (*grpc.ClientConn, error) {
	loadTLS := pki.ClientTLS
	if c.TokenFile != "" {
		loadTLS = pki.AnonymousTLS
	}
	tlsConfig, err := loadTLS(c.TLSDir)
	if err != nil {
		return nil, fmt.Errorf("loading the TLS certificate: %w", err)
	}
	options := []grpc.DialOption{
		grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)),
		grpc.WithDefaultServiceConfig(anyControlPlane),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxSnapshotBytes)),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: backoff.DefaultConfig, MinConnectTimeout: c.ConnectTimeout}),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 20 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
	}
	if c.TokenFile != "" {
		options = append(options, grpc.WithPerRPCCredentials(podToken(c.TokenFile)))
	}
	return grpc.NewClient(c.ControlPlane, options...)
}

// Run connects to the control plane, and reconnects until ctx ends.
func Run(ctx context.Context, c Config, logger *slog.Logger) error {
	key, err := pki.LoadVerifyingKey(filepath.Join(c.TLSDir, pki.VerifyingFile))
	if err != nil {
		return fmt.Errorf("loading the snapshot key: %w", err)
	}
	conn, err := dial(c)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	self, err := loadInstance(filepath.Dir(c.Snapshot), c.Cluster)
	if err != nil {
		return fmt.Errorf("reading the identifier of this gateway: %w", err)
	}

	client := syncpb.NewConfigSyncClient(conn)
	a := &agent{Config: c, logger: logger, client: client, key: key, gateway: newGateway(c.ControlSocket), instance: self}
	go (&costs{agent: a}).follow(ctx)
	backoff := c.MinBackoff
	for {
		// The delays are the ones of this loop, not those of gRPC, which grow to
		// two minutes.
		conn.ResetConnectBackoff()
		connected, err := a.session(ctx)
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
