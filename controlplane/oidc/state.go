package oidc

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"
)

// signIn is what the control plane must remember while a person is at the
// provider. It travels with them, encrypted.
type signIn struct {
	Challenge string    `json:"c"`
	Nonce     string    `json:"n"`
	Verifier  string    `json:"v"`
	ExpiresAt time.Time `json:"e"`
}

type sealer struct{ aead cipher.AEAD }

func newSealer(secret string) sealer {
	key := sha256.Sum256([]byte("soaig sign in " + secret))
	block, _ := aes.NewCipher(key[:])              // 32 bytes are a valid key
	aead, _ := cipher.NewGCMWithRandomNonce(block) // and AES a valid block
	return sealer{aead}
}

func (s sealer) seal(value signIn) string {
	content, _ := json.Marshal(value)                                                // strings and a date always encode
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nil, nil, content, nil)) // #nosec G407 -- this mode draws the nonce itself
}

// open returns false when the text was not made by seal with the same secret.
func (s sealer) open(text string) (value signIn, ok bool) {
	sealed, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return value, false
	}
	content, err := s.aead.Open(nil, nil, sealed, nil)
	if err != nil {
		return value, false
	}
	return value, json.Unmarshal(content, &value) == nil
}
