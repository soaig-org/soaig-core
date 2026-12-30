package pki

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"errors"
)

// newKey draws a key. Those of the versions before 0.13.0 are on the curve P-256, and still work.
func newKey() *ecdsa.PrivateKey { return must(ecdsa.GenerateKey(elliptic.P384(), rand.Reader)) }

var errAlgorithm = errors.New("neither an ECDSA key on P-384 nor an Ed25519 key")

// known tells whether a key may sign documents: ECDSA on P-384 with SHA-384, or Ed25519, that
// the versions before 0.13.0 made.
func known(public crypto.PublicKey) bool {
	switch key := public.(type) {
	case *ecdsa.PublicKey:
		return key.Curve == elliptic.P384()
	case ed25519.PublicKey:
		return true
	default:
		return false
	}
}

// sign works with a known key only.
func sign(key crypto.Signer, document []byte) []byte {
	if private, ok := key.(ed25519.PrivateKey); ok {
		return ed25519.Sign(private, document)
	}
	digest := sha512.Sum384(document)
	return must(key.Sign(rand.Reader, digest[:], crypto.SHA384))
}

func signedBy(public crypto.PublicKey, document, signature []byte) bool {
	switch key := public.(type) {
	case *ecdsa.PublicKey:
		digest := sha512.Sum384(document)
		return ecdsa.VerifyASN1(key, digest[:], signature)
	case ed25519.PublicKey:
		return ed25519.Verify(key, document, signature)
	default:
		return false
	}
}
