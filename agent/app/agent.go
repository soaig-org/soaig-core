// Package app is the agent that runs next to the gateway. It receives
// configuration snapshots from the control plane, verifies them, hands them to
// the gateway through a local file and reports its state. The gateway never
// waits for it.
package app

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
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
	identity pki.Gateway
	// applied tells that the gateway has a new snapshot.
	applied chan struct{}
}

// dial prepares the connection. The agent proves who it is with the token of its
// pod if it has one, or else with a certificate.
func dial(c Config) (*grpc.ClientConn, error) {
	loadTLS := identityOf(c).TLS
	if c.TokenFile != "" {
		loadTLS = func() (*tls.Config, error) { return pki.AnonymousTLS(c.TLSDir) }
	}
	tlsConfig, err := loadTLS()
	if err != nil {
		return nil, fmt.Errorf("loading the TLS certificate: %w", err)
	}
	options := connectionOptions(c, freshTLS{credentials.NewTLS(tlsConfig), loadTLS})
	if c.TokenFile != "" {
		options = append(options, grpc.WithPerRPCCredentials(podToken(c.TokenFile)))
	}
	return grpc.NewClient(c.ControlPlane, options...)
}

func connectionOptions(c Config, transport credentials.TransportCredentials) []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithTransportCredentials(transport),
		grpc.WithDefaultServiceConfig(anyControlPlane),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxSnapshotBytes)),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: delays(c), MinConnectTimeout: c.ConnectTimeout}),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 20 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
	}
}

// delays are the ones of Run: those of gRPC grow to two minutes.
func delays(c Config) backoff.Config {
	config := backoff.DefaultConfig
	config.BaseDelay, config.MaxDelay = c.MinBackoff, c.MaxBackoff
	return config
}

// Run connects to the control plane, and reconnects until ctx ends.
func Run(ctx context.Context, c Config, logger *slog.Logger) error {
	if !enrol(ctx, c, logger) {
		return nil
	}
	if c.Cluster == "" {
		c.Cluster = identityOf(c).Cluster()
	}
	key, err := identityOf(c).VerifyingKey()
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
	a := &agent{Config: c, logger: logger, client: client, key: key, gateway: newGateway(c.ControlSocket), instance: self, identity: identityOf(c), applied: make(chan struct{}, 1)}
	go (&costs{agent: a}).follow(ctx)
	backoff := c.MinBackoff
	for {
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
