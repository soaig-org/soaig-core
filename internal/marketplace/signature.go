package marketplace

import (
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed" // for the official key
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/internal/pki"
)

// statement is what a signature covers: it ties a content to a name, a version and a
// platform, so that nobody can present one plugin as another.
func (r *Release) statement() []byte {
	lines := []string{"soaig-plugin/v1", r.Name, r.Version, r.Package.Platform, r.Package.SHA256}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func digest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Sign fills in the size, the hash and the signature of an archive.
func (r *Release) Sign(content []byte, key ed25519.PrivateKey) {
	r.Package.Size = int64(len(content))
	r.Package.SHA256 = digest(content)
	r.Package.Signature = ed25519.Sign(key, r.statement())
}

// Keys are the public keys whose packages may be installed.
type Keys []ed25519.PublicKey

//go:embed official.pub
var official []byte

// TrustedKeys returns the key of the marketplace of Soaig, and the ones of these files.
func TrustedKeys(files ...string) (Keys, error) {
	key, err := pki.ParseVerifyingKey(official)
	if err != nil {
		return nil, err
	}
	keys := Keys{key}
	for _, file := range files {
		key, err := pki.LoadVerifyingKey(file)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// KeysFromEnv returns the trusted keys, with the ones of the files that
// SOAIG_MARKETPLACE_KEYS lists.
func KeysFromEnv(getenv func(string) string) (Keys, error) {
	return TrustedKeys(strings.FieldsFunc(getenv("SOAIG_MARKETPLACE_KEYS"), func(r rune) bool { return r == ',' || r == ' ' })...)
}

// Verify returns an error unless the archive is one that the owner of a key signed.
func (r *Release) Verify(content []byte, keys Keys) error {
	if err := r.verifyHash(content); err != nil {
		return err
	}
	signed := func(key ed25519.PublicKey) bool { return ed25519.Verify(key, r.statement(), r.Package.Signature) }
	if !slices.ContainsFunc(keys, signed) {
		return errors.New("the signature of the package is not valid")
	}
	return nil
}

func (r *Release) verifyHash(content []byte) error {
	if got := digest(content); got != r.Package.SHA256 {
		return fmt.Errorf("the package has the SHA-256 %s instead of %s", got, r.Package.SHA256)
	}
	return nil
}
