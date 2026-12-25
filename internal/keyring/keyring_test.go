package keyring_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/keyring"
)

func parse(t *testing.T, content ...[]byte) *keyring.Keyring {
	t.Helper()
	ring, err := keyring.Parse(bytes.Join(content, nil))
	if err != nil {
		t.Fatal(err)
	}
	return ring
}

func TestSealAndOpen(t *testing.T) {
	ring := parse(t, keyring.Generate())
	secret := []byte("private key")
	sealed := ring.Seal(secret, "shop/a")
	if bytes.Contains(sealed, secret) || bytes.Equal(sealed, ring.Seal(secret, "shop/a")) {
		t.Error("the secret is not hidden, or two of them look the same")
	}
	if opened, err := ring.Open(sealed, "shop/a"); err != nil || !bytes.Equal(opened, secret) {
		t.Errorf("%q, %v", opened, err)
	}
	if _, err := ring.Open(sealed, "other/a"); err == nil {
		t.Error("a secret can be moved to another owner")
	}
	sealed[len(sealed)-1]++
	if _, err := ring.Open(sealed, "shop/a"); err == nil {
		t.Error("a changed secret is accepted")
	}
}

func TestRotation(t *testing.T) {
	before, after := keyring.Generate(), keyring.Generate()
	old, both, renewed := parse(t, before), parse(t, after, before), parse(t, after)
	sealed := old.Seal([]byte("x"), "")
	if opened, err := both.Open(sealed, ""); err != nil || string(opened) != "x" || both.IsCurrent(sealed) {
		t.Errorf("%q, %v", opened, err)
	}
	if _, err := renewed.Open(sealed, ""); !errors.Is(err, keyring.ErrUnknownKey) {
		t.Errorf("got %v", err)
	}
	if again := both.Seal([]byte("x"), ""); !renewed.IsCurrent(again) {
		t.Error("the first key does not encrypt")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if ring, err := keyring.Load(filepath.Join(dir, "none")); ring != nil || err != nil {
		t.Errorf("%v, %v", ring, err)
	}
	if _, err := keyring.Load(dir); err == nil {
		t.Error("a folder is accepted")
	}
	file := filepath.Join(dir, "encryption.key")
	for content, valid := range map[string]bool{
		string(keyring.Generate()): true, "": false, "c2hvcnQ=": false, "not base64": false,
	} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		ring, err := keyring.Load(file)
		if valid != (err == nil) || valid != (ring != nil) {
			t.Errorf("%q: %v", content, err)
		}
		if err != nil && content != "" && strings.Contains(err.Error(), content) {
			t.Errorf("the error shows the key: %v", err)
		}
	}
}
