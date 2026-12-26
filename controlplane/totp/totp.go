// Package totp checks the codes of the authenticator applications: RFC 6238, with the only
// settings that all of them know, SHA-1, six digits and thirty seconds.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // the applications ignore the other algorithms, and HMAC does not need collisions to be hard
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"time"
)

const (
	secretBytes = 20
	period      = 30
	digits      = 6
	modulo      = 1_000_000
	// drift accepts the code before and the one after: clocks differ, and people type slowly.
	drift = 1
)

// NewSecret returns what the control plane and an application share.
func NewSecret() []byte {
	secret := make([]byte, secretBytes)
	_, _ = rand.Read(secret) // never fails
	return secret
}

// Text is what people type when they cannot scan the address.
func Text(secret []byte) string {
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
}

// URI is what the QR code holds. An application shows the issuer and the account.
func URI(secret []byte, issuer, account string) string {
	query := url.Values{"secret": {Text(secret)}, "issuer": {issuer}}
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + query.Encode()
}

// Check tells whether a code is the one of this moment. It returns its step, which only grows:
// a code whose step is not after the one of the last code was already used.
func Check(secret []byte, code string, now time.Time) (step int64, valid bool) {
	current := now.Unix() / period
	for step := current - drift; step <= current+drift; step++ {
		if subtle.ConstantTimeCompare([]byte(Code(secret, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// Code is the one of a step, the number of periods since 1970.
func Code(secret []byte, step int64) string {
	mac := hmac.New(sha1.New, secret)
	_ = binary.Write(mac, binary.BigEndian, step) // a hash never fails
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff
	return fmt.Sprintf("%0*d", digits, value%modulo)
}
