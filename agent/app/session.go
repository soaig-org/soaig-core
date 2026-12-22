package app

import (
	"context"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// connection is a stream that several goroutines may write to.
type connection struct {
	stream grpc.BidiStreamingClient[syncpb.AgentMessage, syncpb.ControlMessage]
	mu     sync.Mutex // a stream accepts one sender at a time
}

func (c *connection) send(m *syncpb.AgentMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stream.Send(m)
}

// session runs one connection. It returns whether it was established.
func (a *agent) session(ctx context.Context, client syncpb.ConfigSyncClient) (established bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := client.Connect(ctx)
	if err != nil {
		return false, err
	}
	c := &connection{stream: stream}
	status, version := a.gateway.status(ctx)
	hello := &syncpb.Hello{
		AgentVersion: internal.Version, SnapshotVersion: version, Cluster: a.Cluster, InstanceId: a.instance.id,
	}
	if a.instance.moved {
		hello.SnapshotVersion = 0
	}
	if err := c.send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Hello{Hello: hello}}); err != nil {
		return false, err
	}
	if _, err := stream.Header(); err != nil {
		return false, err
	}
	a.logger.Info("connected to the control plane", "address", a.ControlPlane, "snapshot", version)

	go a.report(ctx, c, status, version)
	return true, a.receive(ctx, c)
}

// report sends the state of the gateway at regular intervals, starting with the
// one given.
func (a *agent) report(ctx context.Context, c *connection, status []byte, version uint64) {
	ticker := time.NewTicker(a.ReportPeriod)
	defer ticker.Stop()
	for {
		if status != nil {
			report := &syncpb.Report{SentAt: timestamppb.Now(), SnapshotVersion: version, Status: status}
			// A failure also ends receive, which reconnects.
			_ = c.send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Report{Report: report}})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			status, version = a.gateway.status(ctx)
		}
	}
}

// receive applies and acknowledges snapshots until the stream ends.
func (a *agent) receive(ctx context.Context, c *connection) error {
	for {
		message, err := c.stream.Recv()
		if err != nil {
			return err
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
		if err := c.send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Ack{Ack: ack}}); err != nil {
			return err
		}
	}
}
