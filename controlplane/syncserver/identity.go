package syncserver

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// PodVerifier returns the name of the pod that a token belongs to.
type PodVerifier interface {
	Verify(ctx context.Context, token string) (string, error)
}

var errNoIdentity = status.Error(codes.Unauthenticated, "a client certificate with a valid name is required")

// identify is the only place that names a data plane. The name never comes from
// what the agent says: it is the common name of a verified certificate, or the
// pod that Kubernetes recognizes. A certificate always wins over a token.
func (s *Server) identify(ctx context.Context) (store.DataPlane, error) {
	if name, ok := certificateName(ctx); ok {
		if !config.ValidName(name) {
			return store.DataPlane{}, errNoIdentity
		}
		return store.DataPlane{Name: name}, nil
	}
	token := bearerToken(ctx)
	if s.pods == nil || token == "" {
		return store.DataPlane{}, errNoIdentity
	}
	name, err := s.pods.Verify(ctx, token)
	if err != nil {
		// The reason stays in the logs of the control plane.
		s.logger.Warn("data plane refused", "error", err)
		return store.DataPlane{}, status.Error(codes.Unauthenticated, "the token of the pod is refused")
	}
	if !config.ValidName(name) {
		return store.DataPlane{}, errNoIdentity
	}
	return store.DataPlane{Name: name, Ephemeral: true}, nil
}

// certificateName is the common name of the verified client certificate, if any.
func certificateName(ctx context.Context) (string, bool) {
	info, ok := tlsInfo(ctx)
	if !ok || len(info.State.VerifiedChains) == 0 {
		return "", false
	}
	return info.State.VerifiedChains[0][0].Subject.CommonName, true
}

func tlsInfo(ctx context.Context) (credentials.TLSInfo, bool) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return credentials.TLSInfo{}, false
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	return info, ok
}

func bearerToken(ctx context.Context) string {
	for _, value := range metadata.ValueFromIncomingContext(ctx, "authorization") {
		if token, ok := strings.CutPrefix(value, "Bearer "); ok {
			return token
		}
	}
	return ""
}
