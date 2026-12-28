package syncserver_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// dial opens a connection that several streams use, as the one of an agent.
func (f fixture) dial(t *testing.T, node string) syncpb.ConfigSyncClient {
	t.Helper()
	config, err := pki.Gateway{Dir: filepath.Join(f.dir, node)}.TLS()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(f.addr, grpc.WithTransportCredentials(credentials.NewTLS(config)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return syncpb.NewConfigSyncClient(conn)
}

// open returns a stream that received its first snapshot, or why there is none.
func open(t *testing.T, client syncpb.ConfigSyncClient) (stream, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	connected, err := client.Connect(ctx)
	if err != nil {
		return nil, err
	}
	s := configured{connected}
	_ = s.Send(hello(0)) // Recv tells why it failed
	_, err = s.Recv()
	return s, err
}

func wantRefused(t *testing.T, err error, reason string) {
	t.Helper()
	if status.Code(err) != codes.Unauthenticated || !strings.Contains(err.Error(), reason) {
		t.Errorf("got %v, not %q", err, reason)
	}
}

// comesBack waits until a client whose certificate was replaced is accepted.
func comesBack(t *testing.T, client syncpb.ConfigSyncClient) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := open(t, client)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the new certificate is not used: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRevokedCertificates(t *testing.T) {
	f := start(t, true)
	client, other := f.dial(t, "node-1"), f.dial(t, "payments")
	s, err := open(t, client)
	if err != nil {
		t.Fatal(err)
	}
	if err := pki.Revoke(f.dir, []string{"node-1"}); err != nil {
		t.Fatal(err)
	}
	_, err = s.Recv()
	wantRefused(t, err, "revoked")
	_, err = open(t, client)
	wantRefused(t, err, "revoked")
	if got := <-f.refused; got != "node-1" {
		t.Errorf("%q is reported", got)
	}
	if _, err := open(t, other); status.Code(err) != codes.PermissionDenied { // it does not name its cluster
		t.Errorf("another certificate: got %v", err)
	}

	// A damaged list changes nothing.
	if err := os.WriteFile(filepath.Join(f.dir, "control-plane", pki.RevokedFile), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	_, err = open(t, f.dial(t, "node-1"))
	wantRefused(t, err, "revoked")

	// The same name comes back with a new certificate, without restarting the agent.
	if err := pki.Generate(f.dir, nil, []string{"node-1"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	comesBack(t, client)
}

func TestExpiredCertificates(t *testing.T) {
	f := start(t, true)
	// Long enough to connect on a busy machine: the end is rounded down to a second.
	issueUntil(t, f.dir, "node-1", time.Now().Add(5*time.Second))
	client := f.dial(t, "node-1")
	s, err := open(t, client)
	if err != nil {
		t.Fatal(err)
	}
	if err := pki.Generate(f.dir, nil, []string{"node-1"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	_, err = s.Recv()
	wantRefused(t, err, "expired")
	comesBack(t, client)
}

// issueUntil replaces the certificate of a node by one that ends soon.
func issueUntil(t *testing.T, dir, name string, end time.Time) {
	t.Helper()
	authority, err := tls.LoadX509KeyPair(filepath.Join(dir, "authority", "ca.crt"), filepath.Join(dir, "authority", "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Minute), NotAfter: end,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, authority.Leaf, &key.PublicKey, authority.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	write := func(file, kind string, der []byte) error {
		return os.WriteFile(filepath.Join(dir, name, file), pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600)
	}
	if err := errors.Join(write(pki.CertFile, "CERTIFICATE", cert), write(pki.KeyFile, "PRIVATE KEY", private)); err != nil {
		t.Fatal(err)
	}
}
