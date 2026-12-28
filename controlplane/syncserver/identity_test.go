package syncserver_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// fakePods maps tokens to pods.
type fakePods map[string]kubernetes.Pod

func (f fakePods) Verify(_ context.Context, token string) (kubernetes.Pod, error) {
	if pod, ok := f[token]; ok {
		return pod, nil
	}
	return kubernetes.Pod{}, errors.New("the token is not valid")
}

// connectAs opens a stream with an authorization header, and with the
// certificate of a node unless it is empty.
func (f fixture) connectAs(t *testing.T, authorization, node string) stream {
	t.Helper()
	return f.join(t, authorization, node, "", "")
}

// join does the same, and says that it belongs to a cluster.
func (f fixture) join(t *testing.T, authorization, node, cluster, instance string) stream {
	t.Helper()
	config, err := pki.AnonymousTLS(filepath.Join(f.dir, "node-1"))
	if node != "" {
		config, err = pki.Gateway{Dir: filepath.Join(f.dir, node)}.TLS()
	}
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(f.addr, grpc.WithTransportCredentials(credentials.NewTLS(config)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", authorization)
	s, err := syncpb.NewConfigSyncClient(conn).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	send(t, s, &syncpb.AgentMessage{Message: &syncpb.AgentMessage_Hello{Hello: &syncpb.Hello{Cluster: cluster, InstanceId: instance}}})
	return configured{s}
}

func TestPodsAreNamedByKubernetes(t *testing.T) {
	pods := fakePods{
		"valid":    {Name: "soaig.gateway-x", ServiceAccount: "soaig:gateway"},
		"strange":  {Name: "not a name", ServiceAccount: "soaig:gateway"},
		"stranger": {Name: "soaig.other", ServiceAccount: "soaig:default"},
	}
	f := startWith(t, &fakeStore{saved: make(chan store.DataPlane, 100)}, pods, true)

	receive(t, f.connectAs(t, "Bearer valid", ""))
	if got := <-f.store.saved; got.Name != "soaig.gateway-x" || !got.Ephemeral {
		t.Errorf("%+v", got)
	}
	for _, authorization := range []string{"", "Bearer ", "Bearer other", "Bearer strange", "Bearer stranger", "Basic valid"} {
		if _, err := f.connectAs(t, authorization, "").Recv(); status.Code(err) != codes.Unauthenticated {
			t.Errorf("%q: got %v", authorization, err)
		}
	}
	if len(f.refused) != 1 || <-f.refused != "soaig.other" {
		t.Error("the pod that no cluster accepts is not reported")
	}
}

func TestCertificateWinsOverToken(t *testing.T) {
	f := startWith(t, &fakeStore{saved: make(chan store.DataPlane, 100)}, fakePods{"valid": {Name: "soaig.gateway-x", ServiceAccount: "soaig:gateway"}}, true)
	receive(t, f.connectAs(t, "Bearer valid", "node-1"))
	if got := <-f.store.saved; got.Name != "node-1" || got.Ephemeral {
		t.Errorf("%+v", got)
	}
	// A bad certificate is not saved by a good token.
	if _, err := f.connectAs(t, "Bearer valid", "not a name").Recv(); status.Code(err) != codes.Unauthenticated {
		t.Errorf("got %v", err)
	}
}

func TestTokensAreIgnoredOutsideKubernetes(t *testing.T) {
	f := start(t, false)
	conn, err := grpc.NewClient(f.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	s, err := syncpb.NewConfigSyncClient(conn).Connect(metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer valid"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Errorf("got %v", err)
	}
}
