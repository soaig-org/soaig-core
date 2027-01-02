package syncserver_test

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/controlplane/syncserver"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

var signer = pki.SigningKeys{ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))}

type fakeStore struct {
	mu       sync.Mutex
	snapshot store.Snapshot
	err      error
	failed   int // reads of the snapshot that got err
	notify   func()
	forgets  int
	// clusters go into the next publications.
	clusters   map[string]config.SnapshotCluster
	registered []string
	refused    error // answer of RegisterCluster
	saved      chan store.DataPlane
	costs      []store.CostReport
	// lostCosts is the answer of SaveCosts.
	lostCosts error
	// spent is what CostBudgets says of the budget b1, unless it fails.
	spent       json.Number
	lostBudgets error
	// certificates is what ServedCertificates returns, unless it is nil.
	certificates *store.Served
	// tokens let gateways join, by hash, and removed are the gateways that are gone. Both
	// fail with lostTokens.
	tokens     map[string]store.JoinToken
	removed    []string
	lostTokens error
	// panicsIn is the method with a mistake, if any.
	panicsIn string
	// lostListens is how many times Listen fails before it works.
	lostListens int
	// watches are what people watch, and live receives what the gateways captured.
	watches     []store.Watch
	lostWatches error
	live        chan store.LiveBatch
}

func (f *fakeStore) LatestSnapshot(context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		f.failed++
	}
	return f.snapshot, f.err
}

func (f *fakeStore) set(change func(*fakeStore)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeStore) mayPanic(method string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panicsIn == method {
		panic("a mistake in " + method)
	}
}

func (f *fakeStore) UseJoinToken(_ context.Context, hash, _ string) (store.JoinToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	token, known := f.tokens[hash]
	if f.lostTokens == nil && !known {
		return token, store.ErrNotFound
	}
	return token, f.lostTokens
}

func (f *fakeStore) RemovedCertificates(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.removed, f.lostTokens
}

func (f *fakeStore) ServedCertificates(context.Context) (*store.Served, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.certificates == nil {
		return nil, errors.New("no encryption key")
	}
	return f.certificates, nil
}

func (f *fakeStore) Listen(ctx context.Context, notify func()) error {
	f.mu.Lock()
	f.notify = notify
	lost := f.lostListens > 0
	f.lostListens--
	f.mu.Unlock()
	if lost {
		return errors.New("connection reset")
	}
	notify()
	notify() // two publications in a row wake the server once
	<-ctx.Done()
	return ctx.Err()
}

func (f *fakeStore) SaveDataPlane(_ context.Context, d store.DataPlane) error {
	f.mayPanic("SaveDataPlane")
	f.saved <- d
	return errors.New("the disk is full") // logged, never fatal
}

func (f *fakeStore) ForgetEphemeral(_ context.Context, silence time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if silence >= time.Hour {
		f.forgets++
	}
	return errors.New("the disk is full") // logged, never fatal
}

func (f *fakeStore) SaveCosts(_ context.Context, r store.CostReport) error {
	f.mayPanic("SaveCosts")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.costs = append(f.costs, r)
	return f.lostCosts
}

func (f *fakeStore) CostBudgets(_ context.Context, _, cluster string) ([]store.CostBudget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []store.CostBudget{
		{ID: "b1", Name: cluster, Spent: f.spent}, {ID: "b1", Consumer: "ann", Spent: "3", EachConsumer: true},
	}, f.lostBudgets
}

func (f *fakeStore) ForgetCostReports(context.Context) error {
	return errors.New("the disk is full") // logged, never fatal
}

func (f *fakeStore) RegisterCluster(_ context.Context, name string) error {
	f.mayPanic("RegisterCluster")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registered = append(f.registered, name)
	return f.refused
}

func (f *fakeStore) forgotten() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forgets
}

func (f *fakeStore) failuresLeft() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lostListens
}

func (f *fakeStore) failedReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

func (f *fakeStore) publish(version uint64) {
	f.mu.Lock()
	body, _ := json.Marshal(config.Snapshot{
		Version: version, Clusters: f.clusters,
		Services: []config.SnapshotService{{ID: "1", Workspace: "payments"}, {ID: "2", Workspace: "orders"}},
	})
	f.snapshot = store.Snapshot{Version: version, Body: body, Signature: signer.Sign(body)}
	notify := f.notify
	f.mu.Unlock()
	if notify != nil {
		notify()
	}
}

type fixture struct {
	store *fakeStore
	addr  string
	dir   string
	// refused receives the gateways that proved their name and may not connect.
	refused chan string
}

func start(t *testing.T, secure bool) fixture {
	t.Helper()
	return startWith(t, &fakeStore{saved: make(chan store.DataPlane, 100)}, nil, secure)
}

func startWith(t *testing.T, f *fakeStore, pods syncserver.PodVerifier, secure bool) fixture {
	t.Helper()
	return startIn(t, issueAll(t), f, pods, secure)
}

// issueAll writes the certificates of the control plane and of the gateways.
func issueAll(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := pki.Generate(dir, []string{"127.0.0.1"}, []string{"node-1", "not a name"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	if err := pki.GenerateClusters(dir, []string{"payments", "new"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	return dir
}

func startIn(t *testing.T, dir string, f *fakeStore, pods syncserver.PodVerifier, secure bool) fixture {
	t.Helper()
	certificates, err := pki.LoadControlPlane(filepath.Join(dir, "control-plane"))
	if err != nil {
		t.Fatal(err)
	}
	creds := insecure.NewCredentials()
	if secure {
		tlsConfig, err := certificates.TLS()
		if err != nil {
			t.Fatal(err)
		}
		if pods != nil {
			tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
		}
		creds = syncserver.Credentials(tlsConfig)
	}
	f.publish(1)
	revocations, err := pki.LoadRevocations(filepath.Join(dir, "control-plane"))
	if err != nil {
		t.Fatal(err)
	}
	refused := make(chan string, 100)
	server := syncserver.New(syncserver.Options{
		Refused: func(name string) { refused <- name },
		Store:   f, Signer: signer, Pods: pods, ServiceAccounts: []string{"soaig:gateway"},
		Revocations: revocations, Certificates: certificates, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server.SetRetryListen(time.Millisecond)
	server.SetRefreshPeriod(10 * time.Millisecond)
	server.SetCheckPeriod(10 * time.Millisecond)
	server.SetWatchPeriod(10 * time.Millisecond)
	rpc := grpc.NewServer(append(syncserver.Recovery(slog.New(slog.DiscardHandler)), grpc.Creds(creds))...)
	syncpb.RegisterConfigSyncServer(rpc, server)
	go server.Run(t.Context())
	if f.err == nil {
		server.WaitForSnapshot()
	}
	go func() { _ = rpc.Serve(listener) }()
	t.Cleanup(rpc.Stop)
	return fixture{store: f, addr: listener.Addr().String(), dir: dir, refused: refused}
}

type stream = grpc.BidiStreamingClient[syncpb.AgentMessage, syncpb.ControlMessage]

// configured leaves out the signing keys, which come first in each connection.
type configured struct{ stream }

func (c configured) Recv() (*syncpb.ControlMessage, error) {
	message, err := c.stream.Recv()
	if message.GetSigningKeys() != nil {
		return c.stream.Recv()
	}
	return message, err
}

func (f fixture) connect(t *testing.T, creds credentials.TransportCredentials) stream {
	t.Helper()
	if creds == nil {
		config, err := pki.Gateway{Dir: filepath.Join(f.dir, "node-1")}.TLS()
		if err != nil {
			t.Fatal(err)
		}
		creds = credentials.NewTLS(config)
	}
	conn, err := grpc.NewClient(f.addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	s, err := syncpb.NewConfigSyncClient(conn).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return configured{s}
}

func send(t *testing.T, s stream, message *syncpb.AgentMessage) {
	t.Helper()
	if err := s.Send(message); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func hello(version uint64) *syncpb.AgentMessage {
	return &syncpb.AgentMessage{Message: &syncpb.AgentMessage_Hello{Hello: &syncpb.Hello{AgentVersion: "1", SnapshotVersion: version}}}
}

// receive returns the version of the next snapshot.
func receive(t *testing.T, s stream) uint64 {
	t.Helper()
	for {
		message, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if snapshot := message.GetSnapshot(); snapshot != nil {
			return snapshot.GetVersion()
		}
	}
}

func TestSnapshotsFollowPublications(t *testing.T) {
	f := start(t, true)
	s := f.connect(t, nil)
	send(t, s, hello(0))
	if got := receive(t, s); got != 1 {
		t.Errorf("got %d", got)
	}
	f.store.publish(2)
	if got := receive(t, s); got != 2 {
		t.Errorf("got %d", got)
	}

	// A node that is up to date is accepted at once, and only receives the next
	// one.
	other := f.connect(t, nil)
	send(t, other, hello(2))
	if _, err := other.Header(); err != nil {
		t.Fatal(err)
	}
	<-f.store.saved
	f.store.publish(3)
	if got := receive(t, other); got != 3 {
		t.Errorf("got %d", got)
	}
	// So does a node ahead of the database, after a restored backup.
	ahead := f.connect(t, nil)
	send(t, ahead, hello(99))
	if got := receive(t, ahead); got != 3 {
		t.Errorf("got %d", got)
	}
}

func TestStateIsRecorded(t *testing.T) {
	f := start(t, true)
	s := f.connect(t, nil)
	next := func() store.DataPlane {
		t.Helper()
		select {
		case d := <-f.store.saved:
			return d
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was recorded")
			return store.DataPlane{}
		}
	}
	send(t, s, hello(0))
	if got := next(); got.Name != "node-1" || got.AgentVersion != "1" || got.CertificateStartsAt == nil || got.CertificateExpiresAt == nil {
		t.Errorf("%+v", got)
	}
	ack := func(version uint64, problem string) {
		send(t, s, &syncpb.AgentMessage{Message: &syncpb.AgentMessage_Ack{Ack: &syncpb.Ack{Version: version, Error: problem}}})
	}
	ack(1, "")
	if got := next(); got.SnapshotVersion != 1 || got.LastError != "" {
		t.Errorf("%+v", got)
	}
	ack(2, "refused")
	if got := next(); got.SnapshotVersion != 1 || got.LastError != "refused" {
		t.Errorf("%+v", got)
	}
	send(t, s, &syncpb.AgentMessage{Message: &syncpb.AgentMessage_Report{Report: &syncpb.Report{SnapshotVersion: 4, Status: []byte(`{}`)}}})
	if got := next(); got.SnapshotVersion != 4 || string(got.Status) != "{}" {
		t.Errorf("%+v", got)
	}
	// The agent has a new certificate, that this connection does not show.
	send(t, s, &syncpb.AgentMessage{Message: &syncpb.AgentMessage_Report{Report: &syncpb.Report{
		CertificateStartsAt: &timestamppb.Timestamp{Seconds: 30}, CertificateExpiresAt: &timestamppb.Timestamp{Seconds: 60},
		ReplacedCertificateExpiresAt: &timestamppb.Timestamp{Seconds: 40},
	}}})
	if got := next(); got.CertificateStartsAt.Unix() != 30 || got.CertificateExpiresAt.Unix() != 60 || got.ReplacedCertificateExpiresAt.Unix() != 40 {
		t.Errorf("%+v", got)
	}
	// The administrator gave another one.
	send(t, s, &syncpb.AgentMessage{Message: &syncpb.AgentMessage_Report{Report: &syncpb.Report{}}})
	if got := next(); got.ReplacedCertificateExpiresAt != nil {
		t.Errorf("%+v", got)
	}
	if err := s.CloseSend(); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := s.Recv(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestSettingsAreRecorded(t *testing.T) {
	f := start(t, true)
	for sent, want := range map[string]int{`[{"name":"SOAIG_WORKERS","value":"4"}]`: 1, "": 0, "broken": 0} {
		message := hello(0)
		message.GetHello().Settings = []byte(sent)
		s := f.connect(t, nil)
		send(t, s, message)
		select {
		case got := <-f.store.saved:
			if len(got.Settings) != want {
				t.Errorf("%q: %+v", sent, got.Settings)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was recorded")
		}
	}
}

func TestReportPeriodIsRecorded(t *testing.T) {
	f := start(t, true)
	for _, test := range []struct {
		sent *durationpb.Duration
		want time.Duration
	}{
		{nil, 10 * time.Second}, // an older agent
		{durationpb.New(5 * time.Second), 5 * time.Second},
		{durationpb.New(0), time.Second},
		{durationpb.New(24 * time.Hour), time.Minute},
	} {
		message := hello(0)
		message.GetHello().ReportPeriod = test.sent
		s := f.connect(t, nil)
		send(t, s, message)
		select {
		case got := <-f.store.saved:
			if got.ReportPeriod != test.want {
				t.Errorf("%v: %v", test.sent, got.ReportPeriod)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was recorded")
		}
	}
}

func TestRefusedConnections(t *testing.T) {
	f := start(t, true)
	s := f.connect(t, nil)
	send(t, s, &syncpb.AgentMessage{})
	if _, err := s.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Errorf("got %v", err)
	}
	s = f.connect(t, nil)
	if err := s.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(); err == nil {
		t.Error("a stream without hello must fail")
	}

	tlsConfig, err := pki.Gateway{Dir: filepath.Join(f.dir, "not a name")}.TLS()
	if err != nil {
		t.Fatal(err)
	}
	s = f.connect(t, credentials.NewTLS(tlsConfig))
	if _, err := s.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Errorf("got %v", err)
	}

	// Without a verified certificate there is no identity.
	f = start(t, false)
	s = f.connect(t, insecure.NewCredentials())
	send(t, s, hello(0))
	if _, err := s.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Errorf("got %v", err)
	}
}

func TestDatabaseFailuresDoNotStopTheServer(t *testing.T) {
	f := start(t, true)
	s := f.connect(t, nil)
	send(t, s, hello(0))
	receive(t, s)
	f.store.set(func(f *fakeStore) { f.err = errors.New("down") })
	f.store.notify()
	deadline := time.Now().Add(5 * time.Second)
	for f.store.failedReads() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the server never read the snapshot")
		}
		time.Sleep(time.Millisecond)
	}
	f.store.set(func(f *fakeStore) { f.err = nil })
	f.store.publish(2)
	if got := receive(t, s); got != 2 {
		t.Errorf("got %d", got)
	}
}

func TestLostNotificationsAreRestored(t *testing.T) {
	f := startWith(t, &fakeStore{saved: make(chan store.DataPlane, 100), lostListens: 2}, nil, true)
	s := f.connect(t, nil)
	send(t, s, hello(1))
	deadline := time.Now().Add(5 * time.Second)
	for f.store.failuresLeft() >= 0 {
		if time.Now().After(deadline) {
			t.Fatal("the server gave up")
		}
		time.Sleep(time.Millisecond)
	}
	f.store.publish(2)
	if got := receive(t, s); got != 2 {
		t.Errorf("got %d", got)
	}
}

func TestPodsThatLeftAreForgotten(t *testing.T) {
	f := start(t, true)
	deadline := time.Now().Add(5 * time.Second)
	for f.store.forgotten() < 2 { // a failure does not stop the next one
		if time.Now().After(deadline) {
			t.Fatal("nothing is forgotten")
		}
		time.Sleep(time.Millisecond)
	}
}
