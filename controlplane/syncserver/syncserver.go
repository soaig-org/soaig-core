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
	retryListen = 2 * time.Second
	// Catches a publication whose notification was lost.
	refreshPeriod = 30 * time.Second
)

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

	mu      sync.Mutex
	latest  *syncpb.Snapshot
	changed chan struct{} // closed when latest is replaced
}

// New returns a server. Run must be started for it to follow publications.
func New(s Store, logger *slog.Logger) *Server {
	return &Server{store: s, logger: logger, changed: make(chan struct{})}
}

// Run follows publications until ctx ends.
func (s *Server) Run(ctx context.Context) {
	wake := make(chan struct{}, 1)
	go func() {
		for ctx.Err() == nil {
			err := s.store.Listen(ctx, func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			})
			if ctx.Err() == nil {
				s.logger.Warn("lost the notifications of the database", "error", err)
				sleep(ctx, retryListen+rand.N(retryListen)) // #nosec G404 -- not a secret
			}
		}
	}()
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

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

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

func (s *Server) current() (*syncpb.Snapshot, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest, s.changed
}

// identity is the common name of the verified client certificate.
func identity(ctx context.Context) (string, error) {
	p, _ := peer.FromContext(ctx)
	if p != nil {
		if info, ok := p.AuthInfo.(credentials.TLSInfo); ok && len(info.State.VerifiedChains) > 0 {
			name := info.State.VerifiedChains[0][0].Subject.CommonName
			if config.ValidName(name) {
				return name, nil
			}
		}
	}
	return "", status.Error(codes.Unauthenticated, "a client certificate with a valid name is required")
}

// Connect serves one data plane.
func (s *Server) Connect(stream grpc.BidiStreamingServer[syncpb.AgentMessage, syncpb.ControlMessage]) error {
	ctx := stream.Context()
	name, err := identity(ctx)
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
	go func() { received <- s.receive(stream, name, hello, logger) }()

	sent := hello.GetSnapshotVersion()
	for {
		snapshot, changed := s.current()
		if snapshot != nil && snapshot.GetVersion() != sent {
			message := &syncpb.ControlMessage{Message: &syncpb.ControlMessage_Snapshot{Snapshot: snapshot}}
			if err := stream.Send(message); err != nil {
				return err
			}
			sent = snapshot.GetVersion()
		}
		select {
		case err := <-received:
			return err
		case <-changed:
		}
	}
}

// receive records acknowledgements and reports until the stream ends.
func (s *Server) receive(stream grpc.BidiStreamingServer[syncpb.AgentMessage, syncpb.ControlMessage], name string, hello *syncpb.Hello, logger *slog.Logger) error {
	node := store.DataPlane{Name: name, AgentVersion: hello.GetAgentVersion(), SnapshotVersion: hello.GetSnapshotVersion()}
	for {
		if err := s.store.SaveDataPlane(stream.Context(), node); err != nil && stream.Context().Err() == nil {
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
			node.LastError = ack.GetError()
			if ack.GetError() == "" {
				node.SnapshotVersion = ack.GetVersion()
				logger.Info("snapshot applied", "version", ack.GetVersion())
			} else {
				logger.Error("snapshot refused", "version", ack.GetVersion(), "error", ack.GetError())
			}
		}
		if report := message.GetReport(); report != nil {
			node.SnapshotVersion = report.GetSnapshotVersion()
			node.Status = report.GetStatus()
		}
	}
}
