package pki_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/soaig-org/soaig-core/internal/pki"
)

// rotation is a control plane whose signing key changes, and a gateway.
type rotation struct {
	file    string
	gateway pki.Gateway
}

func newRotation(t *testing.T) rotation {
	t.Helper()
	dir := t.TempDir()
	generate(t, dir, []string{"cp"}, []string{"node"})
	return rotation{
		file:    filepath.Join(dir, "control-plane", pki.SigningFile),
		gateway: pki.Gateway{Dir: filepath.Join(dir, "node"), State: t.TempDir(), Write: write},
	}
}

func (r rotation) keys() pki.SigningKeys { return must(pki.LoadSigningKeys(r.file)) }

func (r rotation) change(t *testing.T, command func(string) error) pki.SigningKeys {
	t.Helper()
	if err := command(r.file); err != nil {
		t.Fatal(err)
	}
	return r.keys()
}

// accepts tells whether a gateway takes what these keys sign.
func accepts(g pki.Gateway, keys pki.SigningKeys) bool {
	trusted, body := must(g.VerifyingKeys()), []byte("{}")
	return trusted.Verify(body, keys.Sign(body)) && trusted.VerifyCertificates(body, keys.SignCertificates(body))
}

func same(a, b pki.SigningKeys) bool {
	return bytes.Equal(a.Verifying().Encode(), b.Verifying().Encode())
}

func TestRotation(t *testing.T) {
	r := newRotation(t)
	first := r.keys()
	trust := func(keys pki.SigningKeys, want bool) {
		t.Helper()
		if changed, err := r.gateway.Trust(keys.Announce()); err != nil || changed != want {
			t.Errorf("%v, %v", changed, err)
		}
	}
	trust(first, false)

	both := r.change(t, pki.RotateSigningKey)
	if len(both) != 2 || !same(both[1:], first) || accepts(r.gateway, both) {
		t.Fatal("the new key is not the first one, or is trusted too early")
	}
	trust(both, true)
	trust(both, false)
	if !accepts(r.gateway, both) || !accepts(r.gateway, first) {
		t.Error("the gateway does not trust both keys")
	}

	last := r.change(t, pki.RetireSigningKeys)
	if len(last) != 1 || !same(last, both[:1]) {
		t.Fatal("the new key does not stay alone")
	}
	trust(last, true)
	if !accepts(r.gateway, last) || accepts(r.gateway, first) {
		t.Error("the gateway still trusts the previous key, or not the new one")
	}
	// Nobody comes back with a key that was removed.
	if _, err := r.gateway.Trust(first.Announce()); !errors.Is(err, pki.ErrSignature) {
		t.Errorf("got %v", err)
	}

	info := must(os.Stat(r.file))
	public := must(os.ReadFile(filepath.Join(filepath.Dir(r.file), pki.VerifyingFile)))
	if info.Mode().Perm() != 0o600 || string(public) != string(last.Verifying().Encode()) {
		t.Errorf("%v, %s", info.Mode(), public)
	}
	if _, err := os.Stat(r.file + ".new"); err == nil {
		t.Error("a copy of the key stays")
	}
}

// The file of the administrator wins again as soon as it changes.
func TestGivenVerifyingKeys(t *testing.T) {
	r := newRotation(t)
	both := r.change(t, pki.RotateSigningKey)
	if _, err := r.gateway.Trust(both.Announce()); err != nil {
		t.Fatal(err)
	}
	other := newRotation(t).keys()
	given := filepath.Join(r.gateway.Dir, pki.VerifyingFile)
	if err := os.WriteFile(given, other.Verifying().Encode(), 0o600); err != nil {
		t.Fatal(err)
	}
	if !accepts(r.gateway, other) || accepts(r.gateway, both) {
		t.Error("the file of the administrator is ignored")
	}

	if err := errors.Join(os.Remove(given), os.Mkdir(given, 0o700)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gateway.Trust(both.Announce()); err == nil {
		t.Error("a file that cannot be read is ignored")
	}
}

func TestRotationOfAGatewayThatJoined(t *testing.T) {
	c, dir := newControlPlane(t)
	r := rotation{file: filepath.Join(dir, pki.SigningFile), gateway: member(t, c, dir, "edge", false)}
	both := r.change(t, pki.RotateSigningKey)
	if _, err := r.gateway.Trust(both.Announce()); err != nil || !accepts(r.gateway, both) {
		t.Errorf("got %v", err)
	}
}

// See "To replace the signing key" in docs/protocol.md.
func TestAGatewayThatMissedARotation(t *testing.T) {
	misses := func(r rotation) pki.SigningKeys {
		t.Helper()
		r.change(t, pki.RotateSigningKey)
		last := r.change(t, pki.RetireSigningKeys)
		if _, err := r.gateway.Trust(last.Announce()); !errors.Is(err, pki.ErrSignature) || accepts(r.gateway, last) {
			t.Fatalf("got %v", err)
		}
		return last
	}
	withFiles := newRotation(t)
	last := misses(withFiles)
	if err := os.WriteFile(filepath.Join(withFiles.gateway.Dir, pki.VerifyingFile), last.Verifying().Encode(), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := withFiles.gateway.Trust(last.Announce()); err != nil || changed || !accepts(withFiles.gateway, last) {
		t.Errorf("with its new file: %v, %v", changed, err)
	}

	c, dir := newControlPlane(t)
	joined := rotation{file: filepath.Join(dir, pki.SigningFile), gateway: member(t, c, dir, "edge", false)}
	last = misses(joined)
	if again := member(t, c, dir, "edge", false); !accepts(again, last) {
		t.Error("a gateway that joins again does not trust the new key")
	}
}

func TestRefusedSigningKeys(t *testing.T) {
	r := newRotation(t)
	stranger := newRotation(t).keys()
	keys, signatures := r.change(t, pki.RotateSigningKey).Announce()
	forged, _ := stranger.Announce()
	_, foreign := stranger.Announce()
	for name, announced := range map[string]struct {
		keys       []byte
		signatures [][]byte
	}{
		"no signature":      {keys, nil},
		"another signature": {keys, foreign},
		"other keys":        {forged, signatures},
		"no key":            {nil, signatures},
	} {
		if _, err := r.gateway.Trust(announced.keys, announced.signatures); !errors.Is(err, pki.ErrSignature) {
			t.Errorf("%s: got %v", name, err)
		}
	}

	failure := errors.New("disk full")
	for _, full := range []string{pki.VerifyingFile, "signing-replaced.pub"} {
		r.gateway.Write = func(name string, content []byte) error {
			if filepath.Base(name) == full {
				return failure
			}
			return write(name, content)
		}
		if _, err := r.gateway.Trust(keys, signatures); !errors.Is(err, failure) {
			t.Errorf("%s: got %v", full, err)
		}
	}
	// What was half written is tried again.
	r.gateway.Write = write
	if changed, err := r.gateway.Trust(keys, signatures); !changed || err != nil || !accepts(r.gateway, r.keys()) {
		t.Errorf("%v, %v", changed, err)
	}
}

func TestRotationFailures(t *testing.T) {
	r := newRotation(t)
	before := must(os.ReadFile(r.file))
	if err := os.Mkdir(r.file+".new", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, command := range []func(string) error{pki.RotateSigningKey, pki.RetireSigningKeys} {
		if command(filepath.Join(t.TempDir(), "none")) == nil {
			t.Error("a missing file is accepted")
		}
		if command(r.file) == nil || string(before) != string(must(os.ReadFile(r.file))) {
			t.Error("the keys changed without a copy")
		}
	}
}
