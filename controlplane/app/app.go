// Package app assembles the control plane: Admin API, configuration sync and
// database.
package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/alerts"
	"github.com/soaig-org/soaig-core/controlplane/guard"
	"github.com/soaig-org/soaig-core/controlplane/issuer"
	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/portal"
	"github.com/soaig-org/soaig-core/controlplane/releases"
	"github.com/soaig-org/soaig-core/controlplane/siem"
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
	signer       pki.SigningKeys
	revoked      *pki.Revocations
	// pods is nil when no Kubernetes account is known.
	pods  *kubernetes.PodVerifier
	store *store.Store
	// signals is nil without monitoring.
	signals *monitoring.Signals
	// signIns is nil without a SIEM.
	signIns *siem.SignIns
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
	if c, err = settle(ctx, c, deps.store, logger); err != nil {
		return err
	}
	listeners, err := listen(ctx, c)
	if err != nil {
		return err
	}
	updates := releases.New(internal.Version, http.DefaultTransport, logger)
	deps.observe(c, logger)
	options := adminOptions(c, deps, updates, logger)
	admin := newAdminServer(options, deps.certificates.ServerTLS())
	configSync := syncserver.New(syncOptions(c, deps, logger))
	rpc := newSyncServer(deps.tls, configSync, logger)

	// The first server that fails stops the others.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	tasks := &guard.Group{Logger: logger}
	tasks.Go(ctx, "configuration sync", configSync.Run)
	if c.UpdateCheck {
		tasks.Go(ctx, "search of a new release", updates.Run)
	}
	watch(ctx, c, options, deps, tasks)
	go func() { cancel(admin.Serve(listeners.admin)) }()
	if listeners.adminTLS != nil {
		go func() { cancel(admin.ServeTLS(listeners.adminTLS, "", "")) }()
	}
	go func() { cancel(rpc.Serve(listeners.sync)) }()
	logger.Info("control plane started", "admin", listeners.admin.Addr().String(), "sync", listeners.sync.Addr().String())
	if ready != nil {
		ready(listeners.admin.Addr(), listeners.sync.Addr())
	}

	<-ctx.Done()
	logger.Info("control plane stopping")
	stop(ctx, admin, rpc, tasks)
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		return cause
	}
	return nil
}

func (c Config) warnInClear(logger *slog.Logger) {
	if c.onlyInClear() {
		logger.Warn("the Admin API and the portal are only served in HTTP: anybody on the way reads the passwords. "+
			"Put a proxy in HTTPS in front of them, or set SOAIG_ADMIN_TLS_LISTEN", "address", c.AdminListen)
	}
}

// onlyInClear tells whether nothing in the configuration speaks of HTTPS for the people. A
// server that only listens on its own machine is somebody trying Soaig, or has a proxy there.
func (c Config) onlyInClear() bool {
	if c.AdminTLSListen != "" || len(c.Addresses.TrustedProxies) > 0 || strings.HasPrefix(c.PublicURL, "https://") {
		return false
	}
	host, _, _ := net.SplitHostPort(c.AdminListen)
	return host != "localhost" && !net.ParseIP(host).IsLoopback()
}

// settle adapts the configuration and the one of the gateways to what the database holds.
func settle(ctx context.Context, c Config, s *store.Store, logger *slog.Logger) (Config, error) {
	c, err := c.keepBehavior(ctx, s, logger)
	if err != nil {
		return c, err
	}
	return c, refresh(ctx, s, logger)
}

// refresh gives the gateways the configuration as this version writes it. One that this
// version refuses does not stop the control plane, where somebody can correct it.
func refresh(ctx context.Context, s *store.Store, logger *slog.Logger) error {
	err := s.Refresh(ctx)
	if invalid := new(config.ValidationError); errors.As(err, &invalid) {
		logger.Error("this version refuses the configuration, the gateways keep the previous one", "error", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("compiling the configuration: %w", err)
	}
	return nil
}

func stop(ctx context.Context, admin *http.Server, rpc *grpc.Server, tasks *guard.Group) {
	stopping, done := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer done()
	_ = admin.Shutdown(stopping)
	// Data planes keep streams open forever: they reconnect to another instance.
	rpc.Stop()
	ended := make(chan struct{})
	go func() {
		tasks.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-stopping.Done(): // a server of emails that is slow does not hold the control plane
	}
}

// observe prepares what notes the problems and the sign-ins, when somebody receives them.
func (d *dependencies) observe(c Config, logger *slog.Logger) {
	c.warnInClear(logger)
	if c.Monitoring {
		d.signals = monitoring.NewSignals(time.Now)
	}
	if c.SIEM != nil {
		d.signIns = &siem.SignIns{Store: d.store, Logger: logger}
	}
}

// load reads the files and opens the database.
func load(ctx context.Context, c Config) (*dependencies, error) {
	catalog, err := config.NewCatalog(api.Schemas, plugins.Folders(c.PluginsDir)...)
	if err != nil {
		return nil, err
	}
	signer, err := pki.LoadSigningKeys(filepath.Join(c.TLSDir, pki.SigningFile))
	if err != nil {
		return nil, fmt.Errorf("loading the signing keys: %w", err)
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
	if len(c.ServiceAccounts) > 0 {
		// A pod has no certificate: the synchronization server checks its token.
		tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
	}
	db, err := store.Open(ctx, c.DatabaseURL, catalog, signer)
	if err != nil {
		return nil, err
	}
	db.TrustPublishers(c.MarketplaceKeys)
	if err := errors.Join(useKeys(ctx, db, keys), createManaged(ctx, c, db), refuseRemoved(ctx, db, revoked)); err != nil {
		db.Close()
		return nil, err
	}
	return &dependencies{tls: tlsConfig, certificates: certificates, signer: signer, revoked: revoked, pods: pods, store: db}, nil
}

// podVerifier returns nil when no Kubernetes account is known.
func podVerifier(c Config) (*kubernetes.PodVerifier, error) {
	if len(c.ServiceAccounts) == 0 && len(c.Controllers) == 0 {
		return nil, nil
	}
	client, err := kubernetes.InCluster(c.KubernetesAPI, c.AccountDir)
	if err != nil {
		return nil, err
	}
	return &kubernetes.PodVerifier{Client: client, Audience: tokenAudience}, nil
}

func useKeys(ctx context.Context, s *store.Store, keys *keyring.Keyring) error {
	if err := s.UseKeys(ctx, keys); err != nil {
		return fmt.Errorf("encrypting the private keys again: %w", err)
	}
	return nil
}

// refuseRemoved keeps out the gateways that an administrator removed.
func refuseRemoved(ctx context.Context, s *store.Store, revoked *pki.Revocations) error {
	removed, err := s.RemovedCertificates(ctx)
	if err != nil {
		return fmt.Errorf("reading which gateways are removed: %w", err)
	}
	revoked.Refuse(removed)
	return nil
}

// createManaged makes sure that the workspace of each controller exists.
func createManaged(ctx context.Context, c Config, s *store.Store) error {
	for _, workspace := range c.Controllers {
		if _, err := s.CreateWorkspace(ctx, workspace, store.Settings{}); err != nil && !errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("creating the workspace %s: %w", workspace, err)
		}
	}
	return nil
}

// listeners are the ports of the control plane. adminTLS is nil when the Admin API has no HTTPS.
type listeners struct{ admin, adminTLS, sync net.Listener }

func listen(ctx context.Context, c Config) (*listeners, error) {
	var opened listeners
	for _, port := range []struct {
		address  string
		listener *net.Listener
	}{{c.AdminListen, &opened.admin}, {c.SyncListen, &opened.sync}, {c.AdminTLSListen, &opened.adminTLS}} {
		if port.address == "" {
			continue
		}
		var err error
		if *port.listener, err = new(net.ListenConfig).Listen(ctx, "tcp", port.address); err != nil {
			opened.close()
			return nil, err
		}
	}
	return &opened, nil
}

func (l *listeners) close() {
	for _, opened := range []net.Listener{l.admin, l.adminTLS, l.sync} {
		if opened != nil {
			_ = opened.Close()
		}
	}
}

// watch looks for problems, tells them, obtains the certificates and lets the gateways of
// this machine join, until ctx ends.
func watch(ctx context.Context, c Config, options adminapi.Options, deps *dependencies, tasks *guard.Group) {
	s, logger := deps.store, options.Logger
	if c.JoinTokenFile != "" {
		tokens := localTokens{Config: c, authority: deps.certificates, store: s, logger: logger}
		tasks.Go(ctx, "join token", tokens.write)
	}
	if s.KeepsCertificates() {
		tasks.Go(ctx, "automatic certificates", issuer.New(s, c.CertificateAuthority, internal.Version, logger).Run)
	}
	if c.Monitoring {
		monitor := monitoring.Monitor{Observe: adminapi.NewObserver(options), Store: s, Logger: logger}
		tasks.Go(ctx, "monitoring", monitor.Run)
	}
	if c.SMTP != nil {
		sender := alerts.Sender{Store: s, Send: c.SMTP.Send, Portal: portalAddress(c), Logger: logger}
		tasks.Go(ctx, "emails", sender.Run)
	}
	if c.AuditRetention > 0 {
		tasks.Go(ctx, "audit log", retention{store: s, age: c.AuditRetention, logger: logger}.run)
	}
	if c.SIEM != nil {
		if !c.SIEM.Encrypted() {
			logger.Warn("the SIEM is reached without TLS: anybody on the way reads the events and the token", "setting", "SOAIG_SIEM_URL")
		}
		sender := siem.Sender{Store: s, SignIns: options.SignIns, Receiver: c.SIEM, Logger: logger}
		tasks.Go(ctx, "SIEM", sender.Run)
	}
}

func syncOptions(c Config, deps *dependencies, logger *slog.Logger) syncserver.Options {
	options := syncserver.Options{
		Store: deps.store, Signer: deps.signer, ServiceAccounts: c.ServiceAccounts,
		Revocations: deps.revoked, Certificates: deps.certificates, Refused: deps.signals.GatewayRefused, Logger: logger,
	}
	if len(c.ServiceAccounts) > 0 {
		options.Pods = deps.pods
	}
	return options
}

func adminOptions(c Config, deps *dependencies, updates *releases.Checker, logger *slog.Logger) adminapi.Options {
	options := adminapi.Options{
		Store: deps.store, Version: internal.Version, Token: c.AdminToken,
		OpenAPI: api.OpenAPI, Schemas: api.Schemas, Portal: openPortal(c.PortalDir, logger), PortalAddress: portalAddress(c),
		SessionDuration: c.SessionDuration, IdleTimeout: c.IdleTimeout, HSTS: c.HSTS, HTTPSOnly: c.HTTPSOnly,
		CertificateAuthority: c.CertificateAuthority,
		Certificate:          deps.certificates.Certificate,
		NewJoinToken:         deps.certificates.JoinToken,
		Addresses:            c.Addresses, SingleSignOn: singleSignOn(c, deps.signer), NewerRelease: updates.Newer,
		Settings: c.Settings, Marketplace: c.Marketplace, MarketplaceKeys: c.MarketplaceKeys,
		Monitoring: c.Monitoring, Signals: deps.signals, SignIns: deps.signIns, MCP: c.MCP, Emails: c.SMTP != nil, Logger: logger,
	}
	if len(c.Controllers) > 0 {
		options.Pods, options.Controllers = deps.pods, c.Controllers
	}
	return options
}

func newAdminServer(options adminapi.Options, tlsConfig *tls.Config) *http.Server {
	// Without this list, a server that starts with its port in HTTP offers HTTP/2 on the one in
	// HTTPS, then does not understand it.
	tlsConfig.NextProtos = []string{"h2", "http/1.1"}
	return &http.Server{
		TLSConfig:         tlsConfig,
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

func newSyncServer(tlsConfig *tls.Config, service syncpb.ConfigSyncServer, logger *slog.Logger) *grpc.Server {
	server := grpc.NewServer(append(syncserver.Recovery(logger),
		grpc.Creds(syncserver.Credentials(tlsConfig)),
		// Detects the nodes that vanished without closing their connection.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 20 * time.Second, Timeout: 10 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
	)...)
	syncpb.RegisterConfigSyncServer(server, service)
	return server
}
