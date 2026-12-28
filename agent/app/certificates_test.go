package app_test

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (c connection) sendCertificates(t *testing.T, body string, key pki.SigningKeys) {
	t.Helper()
	list := &syncpb.Certificates{Body: []byte(body), Signature: key.SignCertificates([]byte(body))}
	if err := c.stream.Send(&syncpb.ControlMessage{Message: &syncpb.ControlMessage_Certificates{Certificates: list}}); err != nil {
		t.Fatal(err)
	}
}

func (c connection) announce(t *testing.T, keys pki.SigningKeys) {
	t.Helper()
	content, signatures := keys.Announce()
	list := &syncpb.SigningKeys{Keys: content, Signatures: signatures}
	if err := c.stream.Send(&syncpb.ControlMessage{Message: &syncpb.ControlMessage_SigningKeys{SigningKeys: list}}); err != nil {
		t.Fatal(err)
	}
}

func TestSigningKeys(t *testing.T) {
	f := setup(t)
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	expect := func(keys pki.SigningKeys, problem string) {
		t.Helper()
		if ack := c.push(t, `{"version":9}`, keys); !strings.Contains(ack.GetError(), problem) || problem == "" && ack.GetError() != "" {
			t.Error(ack)
		}
	}
	_, fresh, _ := ed25519.GenerateKey(nil)
	next := pki.SigningKeys{fresh}

	c.announce(t, next)
	if ack := c.ack(t); !strings.Contains(ack.GetError(), "signature") {
		t.Error(ack)
	}
	c.announce(t, pki.SigningKeys{fresh, f.key[0]})
	c.sendCertificates(t, "first", next)
	if ack := c.ack(t); ack.GetError() != "" {
		t.Error(ack)
	}
	expect(next, "")
	expect(f.key, "")
	c.announce(t, next)
	expect(f.key, "signature")

	// They are on the disk: the next connection starts with them.
	close(c.done)
	c = f.accept(t)
	c.hello(t)
	expect(next, "")

	// Without the file of the administrator, nothing can be checked for now.
	given := filepath.Join(f.config.TLSDir, pki.VerifyingFile)
	content, err := os.ReadFile(given)
	if err := errors.Join(err, os.Remove(given), os.Mkdir(given, 0o700)); err != nil {
		t.Fatal(err)
	}
	c.sendCertificates(t, "second", next)
	if ack := c.ack(t); !strings.Contains(ack.GetError(), pki.VerifyingFile) {
		t.Error(ack)
	}
	c.sendSnapshot(t, `{"version":10}`, next)
	if err := errors.Join(os.Remove(given), os.WriteFile(given, content, 0o600)); err != nil {
		t.Fatal(err)
	}
	for {
		if ack := c.ack(t); ack.GetError() == "" && f.file(t) == `{"version":10}` {
			break
		}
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
	c.sendCertificates(t, "forged", pki.SigningKeys{forged})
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
