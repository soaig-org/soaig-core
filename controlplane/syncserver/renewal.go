package syncserver

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// RenewCertificate gives a gateway its next certificate, for the name that it proves with
// the current one.
func (s *Server) RenewCertificate(ctx context.Context, request *syncpb.CertificateRequest) (*syncpb.RenewedCertificate, error) {
	identity, err := s.identify(ctx)
	if err != nil {
		return nil, err
	}
	if identity.certificate == nil {
		return nil, status.Error(codes.InvalidArgument, "a pod has no certificate to renew")
	}
	name := identity.certificate.Subject.CommonName
	parsed, err := pki.ParseRequest(request.GetRequest())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	certificate, authority, err := s.Certificates.Renew(identity.certificate, parsed)
	if errors.Is(err, pki.ErrNoAuthority) {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if err != nil {
		s.Logger.Warn("certificate not renewed", "certificate", name, "error", err)
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	s.Logger.Info("certificate renewed", "certificate", name)
	return &syncpb.RenewedCertificate{Certificate: certificate, Authority: authority}, nil
}
