package syncserver_test

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (f *fakeStore) PluginPackage(_ context.Context, plugin, sha256 string) (store.PluginPackage, error) {
	switch plugin + "/" + sha256 {
	case "hello/a1":
		return store.PluginPackage{Content: []byte("archive"), Signature: []byte("signature")}, nil
	case "lost/a1":
		return store.PluginPackage{}, errors.New("connection reset")
	}
	return store.PluginPackage{}, store.ErrNotFound
}

func TestPackages(t *testing.T) {
	f := startClusters(t)
	found, err := f.client(t, "payments").GetPackage(t.Context(), &syncpb.PackageRequest{Plugin: "hello", Sha256: "a1"})
	if err != nil || string(found.GetContent()) != "archive" || string(found.GetSignature()) != "signature" {
		t.Errorf("got %v, %v", found, err)
	}
	for _, test := range []struct {
		node, plugin string
		want         codes.Code
	}{
		{"not a name", "hello", codes.Unauthenticated}, {"node-1", "other", codes.NotFound}, {"node-1", "lost", codes.Unavailable},
	} {
		_, err := f.client(t, test.node).GetPackage(t.Context(), &syncpb.PackageRequest{Plugin: test.plugin, Sha256: "a1"})
		if status.Code(err) != test.want {
			t.Errorf("%+v: got %v", test, err)
		}
	}
}
