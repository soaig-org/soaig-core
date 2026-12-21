// Package apikey creates the keys that consumers send to the gateway.
package apikey

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// Generate returns a new key and its hash. The prefix lets secret scanners
// recognize a leaked key.
func Generate() (key, hash string) {
	random := make([]byte, 32)
	_, _ = rand.Read(random) // never fails since Go 1.24
	key = "soaig_" + base64.RawURLEncoding.EncodeToString(random)
	return key, Hash(key)
}

// Hash returns what the configuration stores in place of a key.
func Hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
