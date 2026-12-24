package syncserver

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// GetPackage gives a gateway a plugin that its snapshot lists. Every gateway may read
// them all: a plugin holds no secret, and its configuration is only in the snapshot.
func (s *Server) GetPackage(ctx context.Context, request *syncpb.PackageRequest) (*syncpb.Package, error) {
	if _, err := s.identify(ctx); err != nil {
		return nil, err
	}
	found, err := s.Store.PluginPackage(ctx, request.GetPlugin(), request.GetSha256())
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "this version of the plugin is not installed any more")
	}
	if err != nil {
		s.Logger.Error("cannot read a plugin", "plugin", request.GetPlugin(), "error", err)
		return nil, status.Error(codes.Unavailable, "the plugin cannot be read now")
	}
	return &syncpb.Package{Content: found.Content, Signature: found.Signature}, nil
}
