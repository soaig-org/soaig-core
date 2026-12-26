package app

import (
	"context"
	"crypto/tls"
	"net"
	"path/filepath"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// identityOf keeps the renewed certificate beside the snapshot.
func identityOf(c Config) pki.Gateway {
	return pki.Gateway{Dir: c.TLSDir, State: filepath.Dir(c.Snapshot), Write: writeAtomic}
}

// freshTLS reads the files at each connection: the certificate and the authority may have
// been replaced since the last one.
type freshTLS struct {
	credentials.TransportCredentials
	load func() (*tls.Config, error)
}

func (f freshTLS) ClientHandshake(ctx context.Context, authority string, raw net.Conn) (net.Conn, credentials.AuthInfo, error) {
	config, err := f.load()
	if err != nil {
		return nil, nil, err
	}
	return credentials.NewTLS(config).ClientHandshake(ctx, authority, raw)
}

func (f freshTLS) Clone() credentials.TransportCredentials {
	return freshTLS{f.TransportCredentials.Clone(), f.load}
}

// renew asks for the next certificate in time, until ctx ends.
func (a *agent) renew(ctx context.Context) {
	if a.TokenFile != "" {
		return
	}
	for {
		renewed, err := a.identity.Renew(func(request []byte) (cert, authority []byte, err error) {
			answer, err := a.client.RenewCertificate(ctx, &syncpb.CertificateRequest{Request: request})
			return answer.GetCertificate(), answer.GetAuthority(), err
		})
		switch {
		case renewed && err == nil:
			a.logger.Info("the certificate of this gateway is renewed")
		case err != nil && ctx.Err() == nil && !cannotRenew(err):
			a.logger.Warn("the certificate of this gateway is not renewed", "error", err, "retry_in", a.RenewPeriod)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(a.RenewPeriod):
		}
	}
}

// cannotRenew is true with a control plane that is older, or that does not hold the key of
// the authority. The administrator renews the certificates: nothing went wrong.
func cannotRenew(err error) bool {
	code := status.Code(err)
	return code == codes.Unimplemented || code == codes.FailedPrecondition
}
