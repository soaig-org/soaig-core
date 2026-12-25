// Package keyring encrypts the secrets that the control plane keeps in its database, with
// keys that stay outside of it.
package keyring

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

const (
	keyBytes = 32
	// idBytes is the length of what tells, before a secret, which key encrypted it.
	idBytes = 8
)

// ErrUnknownKey is returned for a secret that none of the keys encrypted.
var ErrUnknownKey = errors.New("no key of the file encrypted this secret")

type key struct {
	id   []byte
	aead cipher.AEAD
}

// Keyring holds the keys of a file. The first one encrypts, and all of them decrypt.
type Keyring struct{ keys []key }

// Generate returns the content of a file with a new key.
func Generate() []byte {
	random := make([]byte, keyBytes)
	_, _ = rand.Read(random) // never fails
	return []byte(base64.StdEncoding.EncodeToString(random) + "\n")
}

// Load reads a file with a key on each line. It returns nil when there is no file.
func Load(file string) (*Keyring, error) {
	content, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ring, err := Parse(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return ring, nil
}

// Parse reads the content of a file.
func Parse(content []byte) (*Keyring, error) {
	ring := &Keyring{}
	for i, line := range strings.Fields(string(content)) {
		secret, err := base64.StdEncoding.DecodeString(line)
		if err != nil || len(secret) != keyBytes {
			return nil, fmt.Errorf("the key %d is not %d bytes in base64", i+1, keyBytes) // never the key itself
		}
		ring.keys = append(ring.keys, newKey(secret))
	}
	if len(ring.keys) == 0 {
		return nil, errors.New("there is no key")
	}
	return ring, nil
}

func newKey(secret []byte) key {
	id := sha256.Sum256(secret)
	block, _ := aes.NewCipher(secret)              // the length is right
	aead, _ := cipher.NewGCMWithRandomNonce(block) // it is AES
	return key{id: id[:idBytes], aead: aead}
}

// Seal encrypts a secret. owner says what it belongs to: Open needs the same one, so that
// a secret copied to another place of the database is worth nothing there.
func (r *Keyring) Seal(secret []byte, owner string) []byte {
	first := r.keys[0]
	return first.aead.Seal(bytes.Clone(first.id), nil, secret, []byte(owner)) //nolint:gosec // it draws the nonce itself
}

// Open decrypts what Seal returned.
func (r *Keyring) Open(sealed []byte, owner string) ([]byte, error) {
	for _, k := range r.keys {
		if encrypted, found := bytes.CutPrefix(sealed, k.id); found {
			return k.aead.Open(nil, nil, encrypted, []byte(owner))
		}
	}
	return nil, ErrUnknownKey
}

// IsCurrent tells whether the first key encrypted this secret. The others can go once it
// is true for all of them.
func (r *Keyring) IsCurrent(sealed []byte) bool { return bytes.HasPrefix(sealed, r.keys[0].id) }
