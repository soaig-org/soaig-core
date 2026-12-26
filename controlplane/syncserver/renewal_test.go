package syncserver_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func certificateRequest(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	request, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestRenewCertificate(t *testing.T) {
	f := start(t, true)
	client := f.dial(t, "node-1")
	answer, err := client.RenewCertificate(t.Context(), &syncpb.CertificateRequest{Request: certificateRequest(t)})
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(answer.GetCertificate())
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil || certificate.Subject.CommonName != "node-1" || len(answer.GetAuthority()) == 0 {
		t.Errorf("%v, %v", certificate, err)
	}
	if _, err := client.RenewCertificate(t.Context(), &syncpb.CertificateRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("without a request: %v", err)
	}
	if err := pki.Revoke(f.dir, []string{"node-1"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for err == nil && time.Now().Before(deadline) { // until the server has read the list
		_, err = client.RenewCertificate(t.Context(), &syncpb.CertificateRequest{Request: certificateRequest(t)})
	}
	wantRefused(t, err, "revoked")
}

func TestRenewCertificateWithoutAuthority(t *testing.T) {
	dir := issueAll(t)
	if err := os.Remove(filepath.Join(dir, "control-plane", "ca.key")); err != nil {
		t.Fatal(err)
	}
	f := startIn(t, dir, &fakeStore{saved: make(chan store.DataPlane, 100)}, nil, true)
	_, err := f.dial(t, "node-1").RenewCertificate(t.Context(), &syncpb.CertificateRequest{Request: certificateRequest(t)})
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("got %v", err)
	}
}

func TestPodsHaveNothingToRenew(t *testing.T) {
	pods := fakePods{"valid": {Name: "soaig.gateway-x", ServiceAccount: "soaig:gateway"}}
	f := startWith(t, &fakeStore{saved: make(chan store.DataPlane, 100)}, pods, true)
	config, err := pki.AnonymousTLS(filepath.Join(f.dir, "node-1"))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(f.addr, grpc.WithTransportCredentials(credentials.NewTLS(config)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := syncpb.NewConfigSyncClient(conn)
	for token, want := range map[string]codes.Code{"valid": codes.InvalidArgument, "other": codes.Unauthenticated} {
		ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+token)
		if _, err := client.RenewCertificate(ctx, &syncpb.CertificateRequest{}); status.Code(err) != want {
			t.Errorf("%s: got %v", token, err)
		}
	}
}
