package app_test

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (c *controlPlane) RenewCertificate(ctx context.Context, request *syncpb.CertificateRequest) (*syncpb.RenewedCertificate, error) {
	c.renewals.Add(1)
	if c.renewal == nil {
		return c.UnimplementedConfigSyncServer.RenewCertificate(ctx, request)
	}
	return c.renewal(request.GetRequest())
}

// age makes the certificate of the gateway old enough to be renewed.
func (f fixture) age(t *testing.T) *x509.Certificate {
	t.Helper()
	authority, err := tls.LoadX509KeyPair(filepath.Join(f.config.TLSDir, "..", "authority", "ca.crt"), filepath.Join(f.config.TLSDir, "..", "authority", "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := pki.Gateway{Dir: f.config.TLSDir}.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	certificate.NotBefore = certificate.NotBefore.AddDate(0, 0, -300)
	certificate.NotAfter = certificate.NotAfter.AddDate(0, 0, -300)
	der, err := x509.CreateCertificate(rand.Reader, certificate, authority.Leaf, certificate.PublicKey, authority.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.config.TLSDir, pki.CertFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	aged, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return aged
}

// shown is the certificate that the agent showed on this connection.
func (c connection) shown(t *testing.T) *x509.Certificate {
	t.Helper()
	p, _ := peer.FromContext(c.stream.Context())
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.PeerCertificates) != 1 {
		t.Fatal("no certificate")
	}
	return info.State.PeerCertificates[0]
}

func TestRenewal(t *testing.T) {
	f := setup(t)
	aged := f.age(t)
	issuer, err := pki.LoadControlPlane(filepath.Join(f.config.TLSDir, "..", "control-plane"))
	if err != nil {
		t.Fatal(err)
	}
	f.plane.renewal = func(request []byte) (*syncpb.RenewedCertificate, error) {
		if f.plane.renewals.Load() == 1 {
			return nil, errors.New("busy")
		}
		parsed, err := pki.ParseRequest(request)
		if err != nil {
			return nil, err
		}
		certificate, authority, err := issuer.Renew(aged, parsed)
		return &syncpb.RenewedCertificate{Certificate: certificate, Authority: authority}, err
	}
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.push(t, `{"version":1}`, f.key)
	if !c.shown(t).Equal(aged) {
		t.Error("the agent has another certificate already")
	}
	for { // the report tells when the new one is there
		if report := c.next(t).GetReport(); report != nil && time.Until(report.GetCertificateExpiresAt().AsTime()) > 300*24*time.Hour {
			if got := report.GetReplacedCertificateExpiresAt(); !got.AsTime().Equal(aged.NotAfter) {
				t.Errorf("the replaced certificate expires at %s", got.AsTime())
			}
			break
		}
	}
	if got := f.plane.renewals.Load(); got != 2 {
		t.Errorf("%d requests", got)
	}
	close(c.done)

	// It is used by the next connection.
	f.startAgent(t)
	for f.accept(t).shown(t).Equal(aged) {
		continue // the first agent opens another stream on its connection
	}
}

// records keeps the logs of several goroutines.
type records struct {
	mu   sync.Mutex
	text strings.Builder
}

func (r *records) Write(line []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.text.Write(line)
}

func (r *records) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.text.String()
}

func TestRenewalThatNobodyOffers(t *testing.T) {
	for name, answer := range map[string]func([]byte) (*syncpb.RenewedCertificate, error){
		"an older control plane": nil,
		"no authority": func([]byte) (*syncpb.RenewedCertificate, error) {
			return nil, status.Error(codes.FailedPrecondition, "no key")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.age(t)
			f.plane.renewal = answer
			var logs records
			f.startAgentWith(t, slog.New(slog.NewTextHandler(&logs, nil)))
			if err := f.accept(t).stream.SendHeader(nil); err != nil {
				t.Fatal(err)
			}
			for f.plane.renewals.Load() < 3 {
				time.Sleep(5 * time.Millisecond)
			}
			if strings.Contains(logs.String(), "not renewed") {
				t.Error("this is not a failure")
			}
		})
	}
}
