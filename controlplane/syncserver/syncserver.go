// Package syncserver sends configuration snapshots to the data planes and
// records their reports.
package syncserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"reflect"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/guard"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/settings"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

const (
	defaultRetryListen = 2 * time.Second
	// Catches a publication whose notification was lost.
	defaultRefreshPeriod = 30 * time.Second
	// How often the certificates of the open connections are checked again.
	defaultCheckPeriod = 10 * time.Second
	// How long the name of a pod that left stays in the list of data planes.
	ephemeralRetention = time.Hour
	// The period of the agents that do not tell it.
	olderReportPeriod = 10 * time.Second
)

type stream = grpc.BidiStreamingServer[syncpb.AgentMessage, syncpb.ControlMessage]

// Store is what the server needs from the database.
type Store interface {
	LatestSnapshot(context.Context) (store.Snapshot, error)
	ServedCertificates(context.Context) (*store.Served, error)
	Listen(ctx context.Context, notify func()) error
	SaveDataPlane(context.Context, store.DataPlane) error
	RegisterCluster(ctx context.Context, name string) error
	ForgetEphemeral(ctx context.Context, silence time.Duration) error
	SaveCosts(context.Context, store.CostReport) error
	ForgetCostReports(context.Context) error
	CostBudgets(ctx context.Context, month, cluster string) ([]store.CostBudget, error)
	UseJoinToken(ctx context.Context, hash, key string) (store.JoinToken, error)
	RemovedCertificates(context.Context) ([]string, error)
	PluginPackage(ctx context.Context, plugin, sha256 string) (store.PluginPackage, error)
	Watches(context.Context) ([]store.Watch, error)
	AddLiveRequests(context.Context, store.LiveBatch) error
	ForgetLiveRequests(context.Context) error
}

// Options configures the server.
type Options struct {
	Store Store
	// Signer checks the published snapshots, and signs the part of a cluster. The gateways
	// learn its keys.
	Signer pki.SigningKeys
	// Pods is nil when every data plane needs a certificate.
	Pods PodVerifier
	// ServiceAccounts are the accounts whose pods receive the whole configuration.
	ServiceAccounts []string
	// Revocations lists the certificates to refuse.
	Revocations *pki.Revocations
	// Certificates renews the ones of the gateways.
	Certificates *pki.ControlPlane
	// Refused receives the name of each gateway that proves it and may not connect.
	Refused func(name string)
	Logger  *slog.Logger
}

// Server implements the ConfigSync service.
type Server struct {
	syncpb.UnimplementedConfigSyncServer
	Options
	// retryListen is the shortest delay before listening to the database again.
	retryListen time.Duration
	// refreshPeriod is the delay between two readings of the latest snapshot.
	refreshPeriod time.Duration
	// checkPeriod is the delay between two checks of a certificate.
	checkPeriod time.Duration
	// watchPeriod is the delay between two readings of what people watch.
	watchPeriod time.Duration
	watches     watchList

	mu      sync.Mutex
	latest  *publication
	changed chan struct{} // closed when latest is replaced
}

// New returns a server. Run must be started for it to follow publications.
func New(options Options) *Server {
	if options.Refused == nil {
		options.Refused = func(string) {}
	}
	return &Server{
		Options: options, retryListen: defaultRetryListen, refreshPeriod: defaultRefreshPeriod,
		checkPeriod: defaultCheckPeriod, watchPeriod: defaultWatchPeriod,
		changed: make(chan struct{}), watches: watchList{changed: make(chan struct{})},
	}
}

// Run follows publications until ctx ends.
func (s *Server) Run(ctx context.Context) {
	// After a panic, Run starts again with new ones.
	ctx, stop := context.WithCancel(ctx)
	tasks := guard.Group{Logger: s.Logger}
	defer tasks.Wait()
	defer stop()
	wake := make(chan struct{}, 1)
	tasks.Go(ctx, "notifications of the database", func(ctx context.Context) { s.listen(ctx, wake) })
	tasks.Go(ctx, "revoked certificates", s.followRevocations)
	tasks.Go(ctx, "watches of the requests", s.followWatches)
	ticker := time.NewTicker(s.refreshPeriod)
	defer ticker.Stop()
	for {
		if err := s.refresh(ctx); err != nil && ctx.Err() == nil {
			s.Logger.Error("cannot read the latest snapshot", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
			s.forget(ctx)
		}
	}
}

func (s *Server) followRevocations(ctx context.Context) {
	for ctx.Err() == nil {
		if err := s.Revocations.Reload(); err != nil {
			s.Logger.Error("cannot read the revoked certificates, the previous list stays", "error", err)
		}
		if removed, err := s.Store.RemovedCertificates(ctx); err == nil {
			s.Revocations.Refuse(removed)
		} else if ctx.Err() == nil {
			s.Logger.Error("cannot read which gateways are removed, the previous list stays", "error", err)
		}
		sleep(ctx, s.checkPeriod)
	}
}

// forget removes the pods that left. Every instance does it, which is harmless.
func (s *Server) forget(ctx context.Context) {
	if err := s.Store.ForgetEphemeral(ctx, ephemeralRetention); err != nil && ctx.Err() == nil {
		s.Logger.Error("cannot forget the data planes that left", "error", err)
	}
	if err := s.Store.ForgetCostReports(ctx); err != nil && ctx.Err() == nil {
		s.Logger.Error("cannot forget the old reports of costs", "error", err)
	}
	if err := s.Store.ForgetLiveRequests(ctx); err != nil && ctx.Err() == nil {
		s.Logger.Error("cannot forget the live requests", "error", err)
	}
}

// listen fills wake after each publication, and survives a lost database.
func (s *Server) listen(ctx context.Context, wake chan<- struct{}) {
	notify := func() {
		select {
		case wake <- struct{}{}:
		default: // a refresh is already due
		}
	}
	for ctx.Err() == nil {
		err := s.Store.Listen(ctx, notify)
		if ctx.Err() == nil {
			s.Logger.Warn("lost the notifications of the database", "error", err)
			sleep(ctx, s.retryListen+rand.N(s.retryListen)) // #nosec G404 -- not a secret
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// certificates reads the certificates of the workspaces, or returns the previous ones.
func (s *Server) certificates(ctx context.Context, previous *publication) *store.Served {
	found, err := s.Store.ServedCertificates(ctx)
	if err == nil {
		return found
	}
	if ctx.Err() == nil {
		s.Logger.Error("cannot read the certificates of the workspaces, the gateways keep the previous ones", "error", err)
	}
	if previous == nil {
		return nil
	}
	return previous.served
}

// refresh replaces the latest snapshot and wakes up the connections.
func (s *Server) refresh(ctx context.Context) error {
	snapshot, err := s.Store.LatestSnapshot(ctx)
	if err != nil {
		return err
	}
	previous, _ := s.current()
	served := s.certificates(ctx, previous)
	if previous != nil && previous.version() == snapshot.Version && reflect.DeepEqual(previous.served, served) {
		return nil
	}
	latest, err := newPublication(snapshot, served, s.Signer)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest = latest
	close(s.changed)
	s.changed = make(chan struct{})
	s.Logger.Info("snapshot published", "version", snapshot.Version, "bytes", len(snapshot.Body))
	return nil
}

// current returns the latest snapshot, and a channel closed when it is replaced.
func (s *Server) current() (*publication, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest, s.changed
}

// Connect serves one data plane.
func (s *Server) Connect(stream stream) error {
	err := s.serve(stream)
	if status.Code(err) == codes.Unauthenticated {
		hangUp(stream.Context())
	}
	return err
}

func (s *Server) serve(stream stream) error {
	identity, err := s.identify(stream.Context())
	if err != nil {
		return err
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	hello := first.GetHello()
	if hello == nil {
		return status.Error(codes.InvalidArgument, "the first message must be hello")
	}
	node, err := identity.join(hello)
	if err != nil {
		return err
	}
	if err := s.register(stream.Context(), node.Cluster); err != nil {
		return err
	}
	logger := s.Logger.With("data_plane", node.Name)
	logger.Info("data plane connected", "agent_version", hello.GetAgentVersion(), "snapshot", hello.GetSnapshotVersion())
	defer logger.Info("data plane disconnected")
	// The agent waits for this answer. Without it, one that already has the last
	// snapshot would report nothing until the next change.
	if err := stream.SendHeader(nil); err != nil {
		return err
	}
	// Before anything that a new key signed.
	if err := stream.Send(s.signingKeys()); err != nil {
		return err
	}

	received := make(chan error, 1)
	node.AgentVersion, node.SnapshotVersion = hello.GetAgentVersion(), hello.GetSnapshotVersion()
	node.CertificateStartsAt, node.CertificateExpiresAt = identity.lifetime()
	node.CertificateLine = identity.line()
	node.Settings = readSettings(hello, logger)
	node.ReportPeriod = reportPeriod(hello)
	go func() {
		received <- recovered(logger, "reports of a data plane", func() error { return s.receive(stream, node, logger) })
	}()
	return s.send(stream, identity, hello.GetSnapshotVersion(), received)
}

func (s *Server) signingKeys() *syncpb.ControlMessage {
	keys, signatures := s.Signer.Announce()
	return &syncpb.ControlMessage{Message: &syncpb.ControlMessage_SigningKeys{SigningKeys: &syncpb.SigningKeys{Keys: keys, Signatures: signatures}}}
}

// readSettings returns nil for an older agent, which does not tell its settings.
func readSettings(hello *syncpb.Hello, logger *slog.Logger) []settings.Setting {
	if len(hello.GetSettings()) == 0 {
		return nil
	}
	var list []settings.Setting
	if err := json.Unmarshal(hello.GetSettings(), &list); err != nil {
		// They are only shown: the gateway still needs its configuration.
		logger.Warn("cannot read the settings of the data plane", "error", err)
		return nil
	}
	return list
}

// reportPeriod is bounded: a gateway must not hide for hours that it stopped.
func reportPeriod(hello *syncpb.Hello) time.Duration {
	if hello.GetReportPeriod() == nil {
		return olderReportPeriod
	}
	return min(max(hello.GetReportPeriod().AsDuration(), settings.MinReportPeriod), settings.MaxReportPeriod)
}

// register makes a cluster that nobody declared visible to the administrators.
func (s *Server) register(ctx context.Context, cluster string) error {
	if latest, _ := s.current(); cluster == "" || latest != nil && latest.declares(cluster) {
		return nil
	}
	if err := s.Store.RegisterCluster(ctx, cluster); err != nil {
		s.Logger.Error("cannot register the cluster", "cluster", cluster, "error", err)
		return status.Error(codes.Unavailable, "the cluster cannot be registered now")
	}
	return nil
}

// send pushes each new snapshot, the certificates and the watches, until the data plane leaves.
// known is the version that the data plane already has. It always receives the certificates
// once: nothing tells which ones it has.
func (s *Server) send(stream stream, identity identity, known uint64, received <-chan error) error {
	check := time.NewTicker(s.checkPeriod)
	defer check.Stop()
	sent := delivery{version: known}
	for {
		latest, changed := s.current()
		watches, watchesChanged := s.watches.current()
		if err := sent.complete(stream, identity, latest, watches); err != nil {
			return err
		}
		select {
		case err := <-received:
			return err
		case <-changed:
		case <-watchesChanged:
		case <-check.C:
			if err := s.stillValid(identity); err != nil {
				return err
			}
		}
	}
}

// delivery is what a data plane has: the version of its snapshot, its certificates once they
// are sent, and what it watches.
type delivery struct {
	version      uint64
	certificates *syncpb.Certificates
	watches      []byte
}

// complete sends what the data plane does not have yet. latest is nil before the first
// publication.
func (d *delivery) complete(stream stream, identity identity, latest *publication, watches []store.Watch) error {
	if latest == nil {
		return nil
	}
	if identity.moved(latest) {
		return status.Error(codes.Aborted, "the cluster of this gateway changed")
	}
	if err := d.update(stream, latest, identity.cluster); err != nil {
		return err
	}
	return d.watch(stream, watchesOf(watches, latest, identity.cluster))
}

// update sends the parts of a publication that the data plane does not have.
func (d *delivery) update(stream stream, latest *publication, cluster string) error {
	if latest.version() != d.version {
		message := &syncpb.ControlMessage{Message: &syncpb.ControlMessage_Snapshot{Snapshot: latest.of(cluster)}}
		if err := stream.Send(message); err != nil {
			return err
		}
		d.version = latest.version()
	}
	wanted := latest.certificatesOf(cluster)
	if wanted == nil || d.certificates != nil && bytes.Equal(wanted.GetBody(), d.certificates.GetBody()) {
		return nil
	}
	d.certificates = wanted
	return stream.Send(&syncpb.ControlMessage{Message: &syncpb.ControlMessage_Certificates{Certificates: wanted}})
}

// watch tells the data plane what to capture, when it changes.
func (d *delivery) watch(stream stream, watches []byte) error {
	if bytes.Equal(watches, d.watches) {
		return nil
	}
	d.watches = watches
	return stream.Send(watchMessage(watches))
}

// receive records acknowledgements, reports and live requests until the stream ends.
func (s *Server) receive(stream stream, node store.DataPlane, logger *slog.Logger) error {
	ctx := stream.Context()
	for {
		if err := s.Store.SaveDataPlane(ctx, node); err != nil && ctx.Err() == nil {
			logger.Error("cannot record the state of the data plane", "error", err)
		}
		message, err := s.nextState(stream, node)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if ack := message.GetAck(); ack != nil {
			acknowledge(&node, ack, logger)
		}
		if report := message.GetReport(); report != nil {
			describe(&node, report)
		}
	}
}

// nextState waits for a message about the state of the data plane, and keeps the live requests
// that come before it.
func (s *Server) nextState(stream stream, node store.DataPlane) (*syncpb.AgentMessage, error) {
	for {
		message, err := stream.Recv()
		if err != nil || message.GetLiveRequests() == nil {
			return message, err
		}
		s.keepLive(stream.Context(), node, message.GetLiveRequests())
	}
}

func describe(node *store.DataPlane, report *syncpb.Report) {
	node.SnapshotVersion = report.GetSnapshotVersion()
	node.Status = report.GetStatus()
	// An older agent does not say it.
	if start, end := report.GetCertificateStartsAt(), report.GetCertificateExpiresAt(); start.IsValid() && end.IsValid() {
		node.CertificateStartsAt, node.CertificateExpiresAt = new(start.AsTime()), new(end.AsTime())
	}
	node.ReplacedCertificateExpiresAt = nil
	if end := report.GetReplacedCertificateExpiresAt(); end.IsValid() {
		node.ReplacedCertificateExpiresAt = new(end.AsTime())
	}
}

func acknowledge(node *store.DataPlane, ack *syncpb.Ack, logger *slog.Logger) {
	node.LastError = ack.GetError()
	if ack.GetError() != "" {
		logger.Error("configuration refused", "version", ack.GetVersion(), "error", ack.GetError())
		return
	}
	node.SnapshotVersion = ack.GetVersion()
	logger.Info("snapshot applied", "version", ack.GetVersion())
}
