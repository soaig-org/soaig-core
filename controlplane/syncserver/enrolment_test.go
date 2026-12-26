package syncserver_test

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (f fixture) anonymous(t *testing.T) syncpb.ConfigSyncClient {
	t.Helper()
	config, err := pki.AnonymousTLS(filepath.Join(f.dir, "node-1"))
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

func TestJoin(t *testing.T) {
	f := start(t, true)
	f.store.tokens = map[string]store.JoinToken{
		apikey.Hash("one"): {Name: "edge"}, apikey.Hash("cluster"): {Name: "x", Cluster: "payments"}, apikey.Hash("file"): {},
	}
	client := f.anonymous(t)
	request := certificateRequest(t)
	parsed, err := pki.ParseRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]string{"one": "edge", "cluster": "payments", "file": "gateway-" + parsed.Key()[:8]} {
		answer, err := client.Join(t.Context(), &syncpb.JoinRequest{Token: token, Request: request})
		if err != nil {
			t.Fatal(err)
		}
		block, _ := pem.Decode(answer.GetCertificate())
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if certificate.Subject.CommonName != want || pki.IsCluster(certificate) != (token == "cluster") {
			t.Errorf("%s: got %s", token, certificate.Subject)
		}
		if key, err := pki.ParseVerifyingKey(answer.GetVerifyingKey()); err != nil || !key.Equal(signer.Public()) {
			t.Errorf("%s: %v, %v", token, key, err)
		}
	}
	if _, err := client.Join(t.Context(), &syncpb.JoinRequest{Token: "other", Request: request}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("a wrong token: %v", err)
	}
	if _, err := client.Join(t.Context(), &syncpb.JoinRequest{Token: "one"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("no request: %v", err)
	}
	f.store.set(func(s *fakeStore) { s.lostTokens = errors.New("no database") })
	if _, err := client.Join(t.Context(), &syncpb.JoinRequest{Token: "one", Request: request}); status.Code(err) != codes.Unavailable {
		t.Errorf("no database: %v", err)
	}
}

func TestJoinTokenOnlyJoins(t *testing.T) {
	f := start(t, true)
	s, err := f.anonymous(t).Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	send(t, s, hello(0))
	if _, err := s.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Errorf("got %v", err)
	}
}

func TestRemovedGateway(t *testing.T) {
	f := start(t, true)
	s := f.connect(t, nil)
	send(t, s, hello(0))
	line := (<-f.store.saved).CertificateLine
	if line == "" {
		t.Fatal("the store does not know the certificate")
	}
	f.store.set(func(s *fakeStore) { s.lostTokens = errors.New("no database") })
	time.Sleep(30 * time.Millisecond) // the previous list stays
	f.store.set(func(s *fakeStore) { s.lostTokens, s.removed = nil, []string{line} })
	var err error
	for err == nil {
		_, err = s.Recv()
	}
	if status.Code(err) != codes.Unauthenticated || !strings.Contains(err.Error(), "revoked") {
		t.Errorf("got %v", err)
	}
}
