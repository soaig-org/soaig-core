package app_test

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (c connection) sendCertificates(t *testing.T, body string, key ed25519.PrivateKey) {
	t.Helper()
	list := &syncpb.Certificates{Body: []byte(body), Signature: pki.SignCertificates(key, []byte(body))}
	if err := c.stream.Send(&syncpb.ControlMessage{Message: &syncpb.ControlMessage_Certificates{Certificates: list}}); err != nil {
		t.Fatal(err)
	}
}

func TestCertificates(t *testing.T) {
	f := setup(t)
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	file := filepath.Join(filepath.Dir(f.config.Snapshot), "certificates.json")
	expect := func(want string) {
		t.Helper()
		if content, err := os.ReadFile(file); err != nil || string(content) != want {
			t.Errorf("%q, %v", content, err)
		}
	}
	// A snapshot tells that what was sent before is done.
	settle := func() {
		t.Helper()
		if ack := c.push(t, `{"version":9}`, f.key); ack.GetError() != "" {
			t.Error(ack)
		}
	}

	c.sendCertificates(t, "first", f.key)
	settle()
	expect("first")
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", info.Mode(), err)
	}
	c.sendCertificates(t, "first", f.key)
	settle()

	_, forged, _ := ed25519.GenerateKey(nil)
	c.sendCertificates(t, "forged", forged)
	if ack := c.ack(t); !strings.Contains(ack.GetError(), "signature") || ack.GetVersion() != 9 {
		t.Error(ack)
	}
	settle()
	expect("first")

	// What cannot be saved is tried again, and the control plane knows when it works.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	c.sendCertificates(t, "second", f.key)
	for range 2 {
		if ack := c.ack(t); !strings.Contains(ack.GetError(), "not saved") {
			t.Error(ack)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	for {
		if ack := c.ack(t); ack.GetError() == "" {
			if ack.GetVersion() != 9 {
				t.Error(ack)
			}
			break
		}
	}
	expect("second")
}
