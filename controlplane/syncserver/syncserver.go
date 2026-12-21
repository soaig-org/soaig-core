// Package syncserver sends configuration snapshots to the data planes and
// records their reports.
package syncserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

const (
	defaultRetryListen = 2 * time.Second
	// Catches a publication whose notification was lost.
	refreshPeriod = 30 * time.Second
)

type stream = grpc.BidiStreamingServer[syncpb.AgentMessage, syncpb.ControlMessage]

// Store is what the server needs from the database.
type Store interface {
	LatestSnapshot(context.Context) (store.Snapshot, error)
	Listen(ctx context.Context, notify func()) error
	SaveDataPlane(context.Context, store.DataPlane) error
}

// Server implements the ConfigSync service.
type Server struct {
	syncpb.UnimplementedConfigSyncServer
	store  Store
	logger *slog.Logger
	// retryListen is the shortest delay before listening to the database again.
	retryListen time.Duration

	mu      sync.Mutex
	latest  *syncpb.Snapshot
	changed chan struct{} // closed when latest is replaced
}

// New returns a server. Run must be started for it to follow publications.
func New(s Store, logger *slog.Logger) *Server {
	return &Server{store: s, logger: logger, retryListen: defaultRetryListen, changed: make(chan struct{})}
}

// Run follows publications until ctx ends.
func (s *Server) Run(ctx context.Context) {
	wake := make(chan struct{}, 1)
	go s.listen(ctx, wake)
	ticker := time.NewTicker(refreshPeriod)
	defer ticker.Stop()
	for {
		if err := s.refresh(ctx); err != nil && ctx.Err() == nil {
			s.logger.Error("cannot read the latest snapshot", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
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
		err := s.store.Listen(ctx, notify)
		if ctx.Err() == nil {
			s.logger.Warn("lost the notifications of the database", "error", err)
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

// refresh replaces the latest snapshot and wakes up the connections.
func (s *Server) refresh(ctx context.Context) error {
	snapshot, err := s.store.LatestSnapshot(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest != nil && s.latest.GetVersion() == snapshot.Version {
		return nil
	}
	s.latest = &syncpb.Snapshot{Version: snapshot.Version, Body: snapshot.Body, Signature: snapshot.Signature}
	close(s.changed)
	s.changed = make(chan struct{})
	s.logger.Info("snapshot published", "version", snapshot.Version, "bytes", len(snapshot.Body))
	return nil
}

// current returns the latest snapshot, and a channel closed when it is replaced.
func (s *Server) current() (*syncpb.Snapshot, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest, s.changed
}

// identity is the common name of the verified client certificate.
func identity(ctx context.Context) (string, error) {
	refused := status.Error(codes.Unauthenticated, "a client certificate with a valid name is required")
	p, ok := peer.FromContext(ctx)
	if !ok {
		return "", refused
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.VerifiedChains) == 0 {
		return "", refused
	}
	name := info.State.VerifiedChains[0][0].Subject.CommonName
	if !config.ValidName(name) {
		return "", refused
	}
	return name, nil
}

// Connect serves one data plane.
func (s *Server) Connect(stream stream) error {
	name, err := identity(stream.Context())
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
	logger := s.logger.With("data_plane", name)
	logger.Info("data plane connected", "agent_version", hello.GetAgentVersion(), "snapshot", hello.GetSnapshotVersion())
	defer logger.Info("data plane disconnected")
	// The agent waits for this answer. Without it, one that already has the last
	// snapshot would report nothing until the next change.
	if err := stream.SendHeader(nil); err != nil {
		return err
	}

	received := make(chan error, 1)
	node := store.DataPlane{Name: name, AgentVersion: hello.GetAgentVersion(), SnapshotVersion: hello.GetSnapshotVersion()}
	go func() { received <- s.receive(stream, node, logger) }()
	return s.send(stream, hello.GetSnapshotVersion(), received)
}

// send pushes each new snapshot until the data plane leaves. known is the version
// that the data plane already has.
func (s *Server) send(stream stream, known uint64, received <-chan error) error {
	for {
		snapshot, changed := s.current()
		if snapshot != nil && snapshot.GetVersion() != known {
			message := &syncpb.ControlMessage{Message: &syncpb.ControlMessage_Snapshot{Snapshot: snapshot}}
			if err := stream.Send(message); err != nil {
				return err
			}
			known = snapshot.GetVersion()
		}
		select {
		case err := <-received:
			return err
		case <-changed:
		}
	}
}

// receive records acknowledgements and reports until the stream ends.
func (s *Server) receive(stream stream, node store.DataPlane, logger *slog.Logger) error {
	ctx := stream.Context()
	for {
		if err := s.store.SaveDataPlane(ctx, node); err != nil && ctx.Err() == nil {
			logger.Error("cannot record the state of the data plane", "error", err)
		}
		message, err := stream.Recv()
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
			node.SnapshotVersion = report.GetSnapshotVersion()
			node.Status = report.GetStatus()
		}
	}
}

func acknowledge(node *store.DataPlane, ack *syncpb.Ack, logger *slog.Logger) {
	node.LastError = ack.GetError()
	if ack.GetError() != "" {
		logger.Error("snapshot refused", "version", ack.GetVersion(), "error", ack.GetError())
		return
	}
	node.SnapshotVersion = ack.GetVersion()
	logger.Info("snapshot applied", "version", ack.GetVersion())
}
