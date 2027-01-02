package app

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// connection is a stream that several goroutines may write to.
type connection struct {
	stream grpc.BidiStreamingClient[syncpb.AgentMessage, syncpb.ControlMessage]
	mu     sync.Mutex // a stream accepts one sender at a time
	// watches are the last ones that the control plane sent, nil before.
	watches atomic.Pointer[syncpb.Watches]
}

func (c *connection) send(m *syncpb.AgentMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stream.Send(m)
}

// session runs one connection. It returns whether it was established.
func (a *agent) session(ctx context.Context) (established bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := a.client.Connect(ctx)
	if err != nil {
		return false, err
	}
	c := &connection{stream: stream}
	active, _ := json.Marshal(a.Settings) // only strings and booleans
	status, version := a.gateway.status(ctx)
	hello := &syncpb.Hello{
		AgentVersion: internal.Version, SnapshotVersion: version, Cluster: a.Cluster, InstanceId: a.instance.id, Settings: active,
		ReportPeriod: durationpb.New(a.ReportPeriod),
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
	go a.renew(ctx)
	go a.live(ctx, c)
	return true, a.receive(ctx, c, version)
}

// report sends the state of the gateway at regular intervals, starting with the
// one given.
func (a *agent) report(ctx context.Context, c *connection, status []byte, version uint64) {
	ticker := time.NewTicker(a.ReportPeriod)
	defer ticker.Stop()
	for {
		if status != nil {
			report := &syncpb.Report{SentAt: timestamppb.Now(), SnapshotVersion: version, Status: status}
			report.CertificateStartsAt, report.CertificateExpiresAt = a.certificateLifetime()
			if replaced := a.identity.Replaced(); a.TokenFile == "" && replaced != nil {
				report.ReplacedCertificateExpiresAt = timestamppb.New(replaced.NotAfter)
			}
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

// certificateLifetime is nil without a certificate. One that cannot be read now may be in
// the middle of its replacement.
func (a *agent) certificateLifetime() (start, end *timestamppb.Timestamp) {
	if a.TokenFile != "" {
		return nil, nil
	}
	certificate, err := a.identity.Certificate()
	if err != nil {
		a.logger.Warn("cannot read the certificate of this gateway", "error", err)
		return nil, nil
	}
	return timestamppb.New(certificate.NotBefore), timestamppb.New(certificate.NotAfter)
}

// inbox holds what the control plane sent and the gateway does not have yet.
type inbox struct {
	*connection
	keys         *syncpb.SigningKeys
	snapshot     *syncpb.Snapshot
	certificates *syncpb.Certificates
	// running is the version of the snapshot that the gateway runs.
	running uint64
	// refusal is the last error of the snapshots, and unsaved the one of the certificates or of the keys.
	refusal, unsaved string
}

// put replaces what waited. A message of a newer control plane may hold nothing known.
func (b *inbox) put(message *syncpb.ControlMessage) {
	switch m := message.GetMessage().(type) {
	case *syncpb.ControlMessage_SigningKeys:
		b.keys = m.SigningKeys
	case *syncpb.ControlMessage_Snapshot:
		b.snapshot = m.Snapshot
	case *syncpb.ControlMessage_Certificates:
		b.certificates = m.Certificates
	case *syncpb.ControlMessage_Watches:
		b.watches.Store(m.Watches)
	}
}

// receive applies what the control plane sends until the stream ends. What failed for a
// reason that may pass, such as a full disk, is tried again: the control plane only sends
// it once.
func (a *agent) receive(ctx context.Context, c *connection, version uint64) error {
	messages := make(chan *syncpb.ControlMessage)
	ended := make(chan error, 1)
	go func() { ended <- listen(ctx, c, messages) }()

	box := &inbox{connection: c, running: version}
	var retry <-chan time.Time // nil, so never ready, when nothing is pending
	for {
		select {
		case err := <-ended:
			return err
		case message := <-messages:
			box.put(message)
		case <-retry:
		}
		if err := a.empty(ctx, box); err != nil {
			return err
		}
		retry = nil
		if box.keys != nil || box.snapshot != nil || box.certificates != nil {
			retry = time.After(a.RetryPeriod)
		}
	}
}

// listen passes on the messages until the stream ends.
func listen(ctx context.Context, c *connection, messages chan<- *syncpb.ControlMessage) error {
	for {
		message, err := c.stream.Recv()
		if err != nil {
			return err
		}
		select {
		case messages <- message:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// empty gives the gateway what waits for it, the keys first: they check the rest. What must
// be tried again stays in the box.
func (a *agent) empty(ctx context.Context, box *inbox) error {
	if box.keys != nil || box.certificates != nil {
		if err := a.answerFiles(box); err != nil {
			return err
		}
	}
	if box.snapshot == nil {
		return nil
	}
	return a.answer(ctx, box)
}

// answer applies the snapshot and acknowledges it.
func (a *agent) answer(ctx context.Context, box *inbox) error {
	version := box.snapshot.GetVersion()
	err := a.apply(ctx, box.snapshot)
	again := err != nil && !isFinal(err)
	if !again {
		box.snapshot = nil
	}
	if err != nil {
		a.logger.Error("snapshot not applied, the gateway keeps the previous one", "version", version, "error", err, "retry", again)
		box.refusal = err.Error()
		return box.acknowledge(version, box.refusal)
	}
	a.logger.Info("snapshot applied", "version", version)
	box.running, box.refusal = version, ""
	select {
	case a.applied <- struct{}{}:
	default: // already told
	}
	return box.acknowledge(version, "")
}

// save empties a place of the box, unless it must be tried again.
func save[T any](pending **T, write func(*T) error) error {
	if *pending == nil {
		return nil
	}
	err := write(*pending)
	if err == nil || isFinal(err) {
		*pending = nil
	}
	return err
}

// answerFiles saves the keys and the certificates. The control plane only hears of them
// when they fail, and when they work again.
func (a *agent) answerFiles(box *inbox) error {
	if err := errors.Join(save(&box.keys, a.trust), save(&box.certificates, a.keep)); err != nil {
		a.logger.Error("the gateway keeps its previous signing keys or certificates", "error", err)
		box.unsaved = err.Error()
		return box.acknowledge(box.running, box.unsaved)
	}
	if box.unsaved == "" {
		return nil
	}
	box.unsaved = ""
	return box.acknowledge(box.running, box.refusal)
}

func (c *connection) acknowledge(version uint64, problem string) error {
	return c.send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Ack{Ack: &syncpb.Ack{Version: version, Error: problem}}})
}
