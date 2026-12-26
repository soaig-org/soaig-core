package app_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/agent/app"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (c *controlPlane) Join(ctx context.Context, request *syncpb.JoinRequest) (*syncpb.Membership, error) {
	if c.membership == nil {
		return c.UnimplementedConfigSyncServer.Join(ctx, request)
	}
	return c.membership(request)
}

// strip takes the files of the gateway, and returns the control plane that lets it join. It
// refuses the first attempts.
func (f *fixture) strip(t *testing.T, name string, cluster bool, refusals int) *pki.ControlPlane {
	t.Helper()
	issuer, err := pki.LoadControlPlane(filepath.Join(f.config.TLSDir, "..", "control-plane"))
	if err != nil {
		t.Fatal(err)
	}
	verifying, err := os.ReadFile(filepath.Join(f.config.TLSDir, pki.VerifyingFile))
	if err != nil {
		t.Fatal(err)
	}
	f.config.TLSDir = filepath.Join(t.TempDir(), "none")
	f.plane.membership = func(request *syncpb.JoinRequest) (*syncpb.Membership, error) {
		if refusals--; refusals >= 0 {
			return nil, status.Error(codes.Unauthenticated, "refused")
		}
		parsed, err := pki.ParseRequest(request.GetRequest())
		if err != nil {
			return nil, err
		}
		certificate, authority, err := issuer.Join(name, cluster, parsed)
		return &syncpb.Membership{Certificate: certificate, Authority: authority, VerifyingKey: verifying}, err
	}
	return issuer
}

func token(t *testing.T, issuer *pki.ControlPlane) string {
	t.Helper()
	value, err := issuer.JoinToken()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestJoinWithAToken(t *testing.T) {
	f := setup(t)
	f.config.JoinToken = token(t, f.strip(t, "edge", false, 2)) + "\n"
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	if name := c.shown(t).Subject.CommonName; name != "edge" {
		t.Errorf("got %q", name)
	}
	if ack := c.push(t, `{"version":1}`, f.key); ack.GetError() != "" {
		t.Error(ack.GetError())
	}
	close(c.done)

	// It does not need the token any more.
	f.plane.membership = nil
	f.startAgent(t)
	f.accept(t).hello(t)
}

func TestJoinAClusterWithAFile(t *testing.T) {
	f := setup(t)
	issuer := f.strip(t, "payments", true, 0)
	f.config.JoinTokenFile = filepath.Join(t.TempDir(), "token")
	f.startGateway(t)
	var log records
	f.startAgentWith(t, slog.New(slog.NewTextHandler(&log, nil)))
	for deadline := time.Now().Add(10 * time.Second); !bytes.Contains([]byte(log.String()), []byte("has not written")); {
		if time.Now().After(deadline) {
			t.Fatalf("the missing file is not reported: %s", log.String())
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.WriteFile(f.config.JoinTokenFile, []byte(token(t, issuer)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if hello := f.accept(t).hello(t); hello.GetCluster() != "payments" {
		t.Errorf("got %q", hello.GetCluster())
	}
}

func TestStopBeforeJoining(t *testing.T) {
	f := setup(t)
	f.strip(t, "edge", false, 0)
	good := f.config.ControlPlane
	f.config.JoinToken = "x"
	for name, change := range map[string]func(){
		"a wrong token":       func() {},
		"no control plane":    func() { f.config.ControlPlane = "127.0.0.1:1" },
		"a delay that lasts":  func() { f.config.MinBackoff, f.config.MaxBackoff = time.Hour, time.Hour },
		"an address in error": func() { f.config.ControlPlane = "\x00:" },
	} {
		f.config.ControlPlane, f.config.MinBackoff = good, time.Millisecond
		change()
		ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
		if err := app.Run(ctx, f.config, logger); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		stop()
	}
}
