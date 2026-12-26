package syncserver

import (
	"context"
	"crypto/ed25519"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// localNameLength is how much of the fingerprint of its key names a gateway that joined with
// the file of the control plane.
const localNameLength = 8

// Join gives a gateway its first certificate, for the name that its token holds.
func (s *Server) Join(ctx context.Context, request *syncpb.JoinRequest) (*syncpb.Membership, error) {
	parsed, err := pki.ParseRequest(request.GetRequest())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	token, err := s.Store.UseJoinToken(ctx, apikey.Hash(request.GetToken()), parsed.Key())
	if errors.Is(err, store.ErrNotFound) {
		s.Logger.Warn("data plane refused", "error", "its join token is unknown, used or expired")
		return nil, status.Error(codes.Unauthenticated, "the join token is unknown, used or expired")
	}
	if err != nil {
		s.Logger.Error("cannot check a join token", "error", err)
		return nil, status.Error(codes.Unavailable, "the join token cannot be checked now")
	}
	name, cluster := token.Name, token.Cluster != ""
	switch {
	case cluster:
		name = token.Cluster
	case name == "":
		name = "gateway-" + parsed.Key()[:localNameLength]
	}
	certificate, authority, err := s.Certificates.Join(name, cluster, parsed)
	if err != nil {
		s.Logger.Error("cannot sign the certificate of a gateway", "certificate", name, "error", err)
		return nil, status.Error(codes.FailedPrecondition, "the certificate cannot be signed")
	}
	s.Logger.Info("data plane joined", "certificate", name)
	verifying, _ := s.Signer.Public().(ed25519.PublicKey)
	return &syncpb.Membership{Certificate: certificate, Authority: authority, VerifyingKey: pki.EncodeVerifyingKey(verifying)}, nil
}
