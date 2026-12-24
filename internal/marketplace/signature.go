package marketplace

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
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

// Verify returns an error unless the archive is the one that the marketplace signed.
func (r *Release) Verify(content []byte, key ed25519.PublicKey) error {
	if got := digest(content); got != r.Package.SHA256 {
		return fmt.Errorf("the package has the SHA-256 %s instead of %s", got, r.Package.SHA256)
	}
	if !ed25519.Verify(key, r.statement(), r.Package.Signature) {
		return errors.New("the signature of the package is not valid")
	}
	return nil
}
