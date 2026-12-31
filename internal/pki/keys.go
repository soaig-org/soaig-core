package pki

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// ErrSignature tells that no trusted key signed something.
var ErrSignature = errors.New("the signature is not valid")

// What precedes a document in its signature. A snapshot is signed as it is, and starts with
// a brace: nothing else can pass for one.
const (
	certificatesContext = "soaig certificates\n"
	signingKeysContext  = "soaig signing keys\n"
)

// SigningKeys sign what the gateways receive. The first one signs. The gateways also trust
// the others, until the new one is known everywhere.
type SigningKeys []crypto.Signer

// VerifyingKeys check what the control plane signs: one of them is enough.
type VerifyingKeys []crypto.PublicKey

// LoadSigningKeys reads the keys of a file, in PEM.
func LoadSigningKeys(file string) (SigningKeys, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	keys, err := parseKeys(content, parsePrivate)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return keys, nil
}

// LoadVerifyingKeys reads the public keys of a file, in PEM.
func LoadVerifyingKeys(file string) (VerifyingKeys, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	keys, err := ParseVerifyingKeys(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return keys, nil
}

// ParseVerifyingKeys reads public keys in PEM.
func ParseVerifyingKeys(content []byte) (VerifyingKeys, error) {
	return parseKeys(content, parsePublic)
}

// parseKeys returns at least one key.
func parseKeys[K any](content []byte, parse func([]byte) (K, error)) ([]K, error) {
	var keys []K
	for block, rest := pem.Decode(content); block != nil; block, rest = pem.Decode(rest) {
		key, err := parse(block.Bytes)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errors.New("no PEM block")
	}
	return keys, nil
}

func parsePrivate(der []byte) (crypto.Signer, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	key, signs := parsed.(crypto.Signer)
	if !signs || !known(key.Public()) {
		return nil, errAlgorithm
	}
	return key, nil
}

func parsePublic(der []byte) (crypto.PublicKey, error) {
	key, err := x509.ParsePKIXPublicKey(der)
	if err == nil && !known(key) {
		err = errAlgorithm
	}
	return key, err
}

// Sign signs a snapshot.
func (k SigningKeys) Sign(body []byte) []byte { return sign(k[0], body) }

// SignCertificates signs a list of public certificates for the gateways.
func (k SigningKeys) SignCertificates(body []byte) []byte {
	return sign(k[0], append([]byte(certificatesContext), body...))
}

// Announce returns the public keys that the gateways must trust from now on, in PEM, and a
// signature by each key: a gateway that only knows one of them accepts them all.
func (k SigningKeys) Announce() (keys []byte, signatures [][]byte) {
	keys = k.Verifying().Encode()
	for _, key := range k {
		signatures = append(signatures, sign(key, append([]byte(signingKeysContext), keys...)))
	}
	return keys, signatures
}

// Secret derives a secret from the key that signs, the same for every instance of the control
// plane. purpose tells it from the other ones.
func (k SigningKeys) Secret(purpose string) string {
	mac := hmac.New(sha256.New, must(x509.MarshalPKCS8PrivateKey(k[0])))
	mac.Write([]byte(purpose))
	return hex.EncodeToString(mac.Sum(nil))
}

// Verifying returns the public keys, in the same order.
func (k SigningKeys) Verifying() VerifyingKeys {
	keys := make(VerifyingKeys, len(k))
	for i, key := range k {
		keys[i] = key.Public()
	}
	return keys
}

// Current tells whether the first key signed a snapshot. The others can go once it is true.
func (k SigningKeys) Current(body, signature []byte) bool {
	return k.Verifying()[:1].Verify(body, signature)
}

// Verify tells whether one of the keys signed a snapshot.
func (k VerifyingKeys) Verify(body, signature []byte) bool {
	return slices.ContainsFunc(k, func(key crypto.PublicKey) bool { return signedBy(key, body, signature) })
}

// VerifyCertificates tells whether one of the keys signed a list of certificates.
func (k VerifyingKeys) VerifyCertificates(body, signature []byte) bool {
	return k.Verify(append([]byte(certificatesContext), body...), signature)
}

// verifyAnnounced tells whether one of the keys signed a list of keys.
func (k VerifyingKeys) verifyAnnounced(keys []byte, signatures [][]byte) bool {
	statement := append([]byte(signingKeysContext), keys...)
	return slices.ContainsFunc(signatures, func(signature []byte) bool { return k.Verify(statement, signature) })
}

func (k VerifyingKeys) equal(others VerifyingKeys) bool {
	return bytes.Equal(k.Encode(), others.Encode())
}

// Encode writes the keys in PEM.
func (k VerifyingKeys) Encode() []byte {
	var content []byte
	for _, key := range k {
		content = append(content, encode("PUBLIC KEY", must(x509.MarshalPKIXPublicKey(key)))...)
	}
	return content
}

func (k SigningKeys) encode() []byte {
	var content []byte
	for _, key := range k {
		content = append(content, encodePrivate(key)...)
	}
	return content
}

// RotateSigningKey puts a new key first in a file of signing keys. The previous ones stay
// after it, for the gateways that do not know it yet.
func RotateSigningKey(file string) error {
	keys, err := LoadSigningKeys(file)
	if err != nil {
		return err
	}
	return append(SigningKeys{newKey()}, keys...).replace(file)
}

// RetireSigningKeys only leaves the first key in a file of signing keys.
func RetireSigningKeys(file string) error {
	keys, err := LoadSigningKeys(file)
	if err != nil {
		return err
	}
	return keys[:1].replace(file)
}

// replace writes the keys, and the public ones beside them. The file keeps its owner, so it
// is not renamed: a complete copy stays beside it until it is written.
func (k SigningKeys) replace(file string) error {
	content, draft := k.encode(), file+".new"
	for _, name := range []string{draft, file} {
		if err := os.WriteFile(name, content, 0o600); err != nil {
			return err
		}
	}
	public := filepath.Join(filepath.Dir(file), VerifyingFile)
	return errors.Join(os.Remove(draft), os.WriteFile(public, k.Verifying().Encode(), 0o644)) // #nosec G306 -- it is public
}
