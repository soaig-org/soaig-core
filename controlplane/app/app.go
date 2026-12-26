// Package app assembles the control plane: Admin API, configuration sync and
// database.
package app

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/alerts"
	"github.com/soaig-org/soaig-core/controlplane/issuer"
	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/portal"
	"github.com/soaig-org/soaig-core/controlplane/releases"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/controlplane/syncserver"
	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
	"github.com/soaig-org/soaig-core/plugins"
)

const (
	shutdownTimeout = 10 * time.Second
	// The audience of the tokens that pods present.
	tokenAudience = "soaig-control-plane"
)

// dependencies is what the servers share.
type dependencies struct {
	tls *tls.Config
	// certificates are the ones between the control plane and the gateways.
	certificates *pki.ControlPlane
	signer       ed25519.PrivateKey
	revoked      *pki.Revocations
	pods         syncserver.PodVerifier
	store        *store.Store
	// signals is nil without monitoring.
	signals *monitoring.Signals
}

// Run serves until ctx ends. ready, if any, receives the listening addresses.
func Run(ctx context.Context, c Config, logger *slog.Logger, ready func(admin, sync net.Addr)) error {
	if err := createKeys(ctx, c, logger); err != nil {
		return err
	}
	deps, err := load(ctx, c)
	if err != nil {
		return err
	}
	defer deps.store.Close()
	adminListener, syncListener, err := listen(ctx, c)
	if err != nil {
		return err
	}
	updates := releases.New(internal.Version, http.DefaultTransport, logger)
	if c.Monitoring {
		deps.signals = monitoring.NewSignals(time.Now)
	}
	options := adminOptions(c, deps, updates, logger)
	admin := newAdminServer(options)
	configSync := syncserver.New(syncserver.Options{
		Store: deps.store, Signer: deps.signer, Pods: deps.pods, ServiceAccounts: c.ServiceAccounts,
		Revocations: deps.revoked, Certificates: deps.certificates, Refused: deps.signals.GatewayRefused, Logger: logger,
	})
	rpc := newSyncServer(deps.tls, configSync)

	// The first server that fails stops the others.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go configSync.Run(ctx)
	if c.UpdateCheck {
		go updates.Run(ctx)
	}
	watch(ctx, c, options, deps)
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

// load reads the files and opens the database.
func load(ctx context.Context, c Config) (*dependencies, error) {
	catalog, err := config.NewCatalog(api.Schemas, plugins.Folders(c.PluginsDir)...)
	if err != nil {
		return nil, err
	}
	signer, err := pki.LoadSigningKey(filepath.Join(c.TLSDir, pki.SigningFile))
	if err != nil {
		return nil, fmt.Errorf("loading the signing key: %w", err)
	}
	certificates, err := pki.LoadControlPlane(c.TLSDir)
	if err != nil {
		return nil, err
	}
	tlsConfig, err := certificates.TLS()
	if err != nil {
		return nil, fmt.Errorf("loading the TLS certificate: %w", err)
	}
	revoked, err := pki.LoadRevocations(c.TLSDir)
	if err != nil {
		return nil, fmt.Errorf("loading the revoked certificates: %w", err)
	}
	keys, err := keyring.Load(filepath.Join(c.TLSDir, pki.EncryptionFile))
	if err != nil {
		return nil, fmt.Errorf("loading the encryption keys: %w", err)
	}
	pods, err := podVerifier(c)
	if err != nil {
		return nil, err
	}
	if pods != nil {
		// A pod has no certificate: the synchronization server checks its token.
		tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
	}
	db, err := store.Open(ctx, c.DatabaseURL, catalog, signer)
	if err != nil {
		return nil, err
	}
	if err := db.UseKeys(ctx, keys); err != nil {
		db.Close()
		return nil, fmt.Errorf("encrypting the private keys again: %w", err)
	}
	removed, err := db.RemovedCertificates(ctx)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("reading which gateways are removed: %w", err)
	}
	revoked.Refuse(removed)
	return &dependencies{tls: tlsConfig, certificates: certificates, signer: signer, revoked: revoked, pods: pods, store: db}, nil
}

// podVerifier returns nil when every data plane needs a certificate.
func podVerifier(c Config) (syncserver.PodVerifier, error) {
	if len(c.ServiceAccounts) == 0 {
		return nil, nil
	}
	client, err := kubernetes.InCluster(c.KubernetesAPI, c.AccountDir)
	if err != nil {
		return nil, err
	}
	return &kubernetes.PodVerifier{Client: client, Audience: tokenAudience}, nil
}

func listen(ctx context.Context, c Config) (admin, sync net.Listener, err error) {
	var listen net.ListenConfig
	if admin, err = listen.Listen(ctx, "tcp", c.AdminListen); err != nil {
		return nil, nil, err
	}
	if sync, err = listen.Listen(ctx, "tcp", c.SyncListen); err != nil {
		_ = admin.Close()
		return nil, nil, err
	}
	return admin, sync, nil
}

// watch looks for problems, tells them, obtains the certificates and lets the gateways of
// this machine join, until ctx ends.
func watch(ctx context.Context, c Config, options adminapi.Options, deps *dependencies) {
	s := deps.store
	if c.JoinTokenFile != "" {
		go localTokens{Config: c, authority: deps.certificates, store: s, logger: options.Logger}.write(ctx)
	}
	if s.KeepsCertificates() {
		go issuer.New(s, c.CertificateAuthority, internal.Version, options.Logger).Run(ctx)
	}
	if c.Monitoring {
		monitor := monitoring.Monitor{Observe: adminapi.NewObserver(options), Store: s, Logger: options.Logger}
		go monitor.Run(ctx)
	}
	if c.SMTP != nil {
		sender := alerts.Sender{Store: s, Send: c.SMTP.Send, Portal: portalAddress(c), Logger: options.Logger}
		go sender.Run(ctx)
	}
}

func adminOptions(c Config, deps *dependencies, updates *releases.Checker, logger *slog.Logger) adminapi.Options {
	return adminapi.Options{
		Store: deps.store, Version: internal.Version, Token: c.AdminToken,
		OpenAPI: api.OpenAPI, Schemas: api.Schemas, Portal: openPortal(c.PortalDir, logger), PortalAddress: portalAddress(c),
		CertificateAuthority: c.CertificateAuthority,
		Certificate:          deps.certificates.Certificate,
		NewJoinToken:         deps.certificates.JoinToken,
		Addresses:            c.Addresses, SingleSignOn: singleSignOn(c), NewerRelease: updates.Newer,
		Settings: c.Settings, Marketplace: c.Marketplace, MarketplaceKeys: c.MarketplaceKeys,
		Monitoring: c.Monitoring, Signals: deps.signals, MCP: c.MCP, Emails: c.SMTP != nil, Logger: logger,
	}
}

func newAdminServer(options adminapi.Options) *http.Server {
	return &http.Server{
		Handler:           adminapi.New(options),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// openPortal returns nil without portal. The control plane does its work without
// it, for example when it runs from its sources.
func openPortal(dir string, logger *slog.Logger) http.Handler {
	if dir == "" {
		return nil
	}
	handler, err := portal.Open(os.DirFS(dir))
	if err != nil {
		logger.Warn("the admin portal is not installed", "error", err)
		return nil
	}
	return handler
}

func newSyncServer(tlsConfig *tls.Config, service syncpb.ConfigSyncServer) *grpc.Server {
	server := grpc.NewServer(
		grpc.Creds(syncserver.Credentials(tlsConfig)),
		// Detects the nodes that vanished without closing their connection.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 20 * time.Second, Timeout: 10 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
	)
	syncpb.RegisterConfigSyncServer(server, service)
	return server
}
