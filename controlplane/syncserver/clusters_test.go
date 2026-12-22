package syncserver_test

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

func startClusters(t *testing.T) fixture {
	t.Helper()
	pods := fakePods{"pod": {Name: "payments.gateway-x", ServiceAccount: "payments:gateway"}}
	return startWith(t, &fakeStore{
		saved:    make(chan store.DataPlane, 100),
		clusters: map[string]config.SnapshotCluster{"payments": {Workspaces: []string{"payments"}, ServiceAccounts: []string{"payments:gateway"}}},
	}, pods, true)
}

// workspaces returns those of a signed snapshot.
func workspaces(t *testing.T, s stream) []string {
	t.Helper()
	message, err := s.Recv()
	if err != nil {
		t.Fatal(err)
	}
	received := message.GetSnapshot()
	public, _ := signer.Public().(ed25519.PublicKey)
	if !ed25519.Verify(public, received.GetBody(), received.GetSignature()) {
		t.Error("the signature is wrong")
	}
	var content config.Snapshot
	if err := json.Unmarshal(received.GetBody(), &content); err != nil {
		t.Fatal(err)
	}
	if content.Version != received.GetVersion() {
		t.Errorf("version %d in %d", content.Version, received.GetVersion())
	}
	names := []string{}
	for _, service := range content.Services {
		names = append(names, service.Workspace)
	}
	return names
}

func TestClustersReceiveTheirWorkspaces(t *testing.T) {
	f := startClusters(t)
	first, second := f.join(t, "", "payments", "payments", "a1"), f.join(t, "", "payments", "payments", "a2")
	for _, s := range []stream{first, second, f.join(t, "Bearer pod", "", "payments", "a3")} {
		if got := workspaces(t, s); !slices.Equal(got, []string{"payments"}) {
			t.Errorf("got %v", got)
		}
	}
	if got := workspaces(t, f.connectAs(t, "", "node-1")); len(got) != 2 {
		t.Errorf("without cluster: got %v", got)
	}
	if got := workspaces(t, f.join(t, "", "new", "new", "a1")); len(got) != 0 {
		t.Errorf("a cluster that nobody declared: got %v", got)
	}

	seen := map[string]store.DataPlane{}
	for len(seen) < 5 {
		select {
		case d := <-f.store.saved:
			seen[d.Name] = d
		case <-time.After(5 * time.Second):
			t.Fatalf("only %v", seen)
		}
	}
	for name, want := range map[string]string{"payments.a1": "payments", "payments.a2": "payments", "payments.gateway-x": "payments", "new.a1": "new", "node-1": ""} {
		if got, found := seen[name]; !found || got.Cluster != want || got.Ephemeral != (want != "") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	f.store.mu.Lock()
	if !slices.Equal(f.store.registered, []string{"new"}) {
		t.Errorf("registered %v", f.store.registered)
	}
	f.store.clusters = map[string]config.SnapshotCluster{"payments": {Workspaces: []string{"orders"}}}
	f.store.mu.Unlock()
	f.store.publish(2)
	if got := workspaces(t, first); !slices.Equal(got, []string{"orders"}) {
		t.Errorf("after a change: got %v", got)
	}
}

func TestClustersMustProveTheirName(t *testing.T) {
	f := startClusters(t)
	for _, c := range []struct {
		name, authorization, node, cluster, instance string
		want                                         codes.Code
	}{
		{"another cluster", "", "new", "payments", "a1", codes.PermissionDenied},
		{"certificate of one gateway", "", "node-1", "payments", "a1", codes.PermissionDenied},
		{"certificate of a cluster, not named", "", "payments", "", "a1", codes.PermissionDenied},
		{"pod of another cluster", "Bearer pod", "", "new", "a1", codes.PermissionDenied},
		{"no identifier", "", "payments", "payments", "", codes.InvalidArgument},
		{"wrong identifier", "", "payments", "payments", "a b", codes.InvalidArgument},
	} {
		if _, err := f.join(t, c.authorization, c.node, c.cluster, c.instance).Recv(); status.Code(err) != c.want {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
	f.store.mu.Lock()
	f.store.refused = errors.New("connection reset")
	f.store.mu.Unlock()
	if _, err := f.join(t, "", "new", "new", "a1").Recv(); status.Code(err) != codes.Unavailable {
		t.Errorf("lost database: got %v", err)
	}
}

func TestForgedSnapshotsAreNotServed(t *testing.T) {
	forged := &fakeStore{saved: make(chan store.DataPlane, 100)}
	f := startWith(t, forged, fakePods{"pod": kubernetes.Pod{Name: "a.b", ServiceAccount: "payments:gateway"}}, true)
	s := f.connectAs(t, "", "node-1")
	receive(t, s)
	set := func(snapshot store.Snapshot) {
		forged.mu.Lock()
		forged.snapshot = snapshot
		forged.mu.Unlock()
		forged.notify()
	}
	set(store.Snapshot{Version: 2, Body: []byte(`{"version":2}`), Signature: []byte("wrong")})
	set(store.Snapshot{Version: 3, Body: []byte("not JSON"), Signature: ed25519.Sign(signer, []byte("not JSON"))})
	time.Sleep(30 * time.Millisecond)
	forged.publish(4)
	if got := receive(t, s); got != 4 {
		t.Errorf("version %d was served", got)
	}
}

// Before the first snapshot, nobody knows the cluster of a pod. The account is
// also one that may receive everything, which must not happen.
func TestPodsWaitForTheClusters(t *testing.T) {
	f := startWith(t, &fakeStore{saved: make(chan store.DataPlane, 100), err: errors.New("connection reset")},
		fakePods{"pod": {Name: "soaig.gateway-x", ServiceAccount: "soaig:gateway"}}, true)
	if _, err := f.connectAs(t, "Bearer pod", "").Recv(); status.Code(err) != codes.Unavailable {
		t.Errorf("got %v", err)
	}
}

func TestPodsFollowTheirCluster(t *testing.T) {
	f := startWith(t, &fakeStore{saved: make(chan store.DataPlane, 100)},
		fakePods{"pod": {Name: "soaig.gateway-x", ServiceAccount: "soaig:gateway"}}, true)
	s := f.connectAs(t, "Bearer pod", "")
	if got := workspaces(t, s); len(got) != 2 {
		t.Fatalf("without cluster: got %v", got)
	}
	f.store.mu.Lock()
	f.store.clusters = map[string]config.SnapshotCluster{"payments": {Workspaces: []string{"payments"}, ServiceAccounts: []string{"soaig:gateway"}}}
	f.store.mu.Unlock()
	f.store.publish(2)
	if _, err := s.Recv(); status.Code(err) != codes.Aborted {
		t.Errorf("got %v", err)
	}
	if _, err := f.connectAs(t, "Bearer pod", "").Recv(); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a gateway that does not name its cluster: got %v", err)
	}
	if got := workspaces(t, f.join(t, "Bearer pod", "", "payments", "")); !slices.Equal(got, []string{"payments"}) {
		t.Errorf("got %v", got)
	}
}
