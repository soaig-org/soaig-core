// Package app assembles the control plane: Admin API, configuration sync and
// database.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/controlplane/syncserver"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
	"github.com/soaig-org/soaig-core/plugins"
)

const (
	minTokenLength  = 32
	shutdownTimeout = 10 * time.Second
)

// Config is read from the environment.
type Config struct {
	DatabaseURL string
	AdminToken  string
	AdminListen string
	SyncListen  string
	TLSDir      string
	// PluginsDir holds the plugins that are not official ones, if any.
	PluginsDir string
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
		DatabaseURL: getenv("SOAIG_DATABASE_URL"),
		AdminToken:  getenv("SOAIG_ADMIN_TOKEN"),
		AdminListen: or("SOAIG_ADMIN_LISTEN", ":8001"),
		SyncListen:  or("SOAIG_SYNC_LISTEN", ":8005"),
		TLSDir:      or("SOAIG_TLS_DIR", "/etc/soaig/tls"),
		PluginsDir:  getenv("SOAIG_PLUGINS_DIR"),
	}
	if c.DatabaseURL == "" {
		return c, errors.New("SOAIG_DATABASE_URL is required")
	}
	if len(c.AdminToken) < minTokenLength {
		return c, fmt.Errorf("SOAIG_ADMIN_TOKEN must have at least %d characters", minTokenLength)
	}
	return c, nil
}

// Run serves until ctx ends. ready, if any, receives the listening addresses.
func Run(ctx context.Context, c Config, logger *slog.Logger, ready func(admin, sync net.Addr)) error {
	catalog, err := config.NewCatalog(api.Schemas, plugins.Folders(c.PluginsDir)...)
	if err != nil {
		return err
	}
	signer, err := pki.LoadSigningKey(filepath.Join(c.TLSDir, pki.SigningFile))
	if err != nil {
		return fmt.Errorf("loading the signing key: %w", err)
	}
	tlsConfig, err := pki.ServerTLS(c.TLSDir)
	if err != nil {
		return fmt.Errorf("loading the TLS certificate: %w", err)
	}
	db, err := store.Open(ctx, c.DatabaseURL, signer)
	if err != nil {
		return err
	}
	defer db.Close()

	var listen net.ListenConfig
	adminListener, err := listen.Listen(ctx, "tcp", c.AdminListen)
	if err != nil {
		return err
	}
	syncListener, err := listen.Listen(ctx, "tcp", c.SyncListen)
	if err != nil {
		_ = adminListener.Close()
		return err
	}

	admin := &http.Server{
		Handler: adminapi.New(adminapi.Options{
			Store: db, Catalog: catalog, Token: c.AdminToken, OpenAPI: api.OpenAPI, Schemas: api.Schemas, Logger: logger,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	configSync := syncserver.New(db, logger)
	rpc := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(tlsConfig)),
		// Detects the nodes that vanished without closing their connection.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 20 * time.Second, Timeout: 10 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
	)
	syncpb.RegisterConfigSyncServer(rpc, configSync)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go configSync.Run(ctx)
	go func() { cancel(admin.Serve(adminListener)) }()
	go func() { cancel(rpc.Serve(syncListener)) }()
	logger.Info("control plane started", "admin", adminListener.Addr().String(), "sync", syncListener.Addr().String())
	if ready != nil {
		ready(adminListener.Addr(), syncListener.Addr())
	}

	<-ctx.Done()
	logger.Info("control plane stopping")
	stopping, done := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer done()
	_ = admin.Shutdown(stopping)
	// Data planes keep streams open forever: they reconnect to another instance.
	rpc.Stop()
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		return cause
	}
	return nil
}
