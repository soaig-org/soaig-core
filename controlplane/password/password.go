// Package password hashes the passwords of the users.
package password

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"runtime"
	"strconv"
	"strings"
)

const (
	algorithm = "pbkdf2-sha256"
	// The cost that OWASP recommends for this algorithm.
	iterations = 600_000
	saltBytes  = 16
	hashBytes  = 32
)

// slots limits how many passwords are checked at the same time: strangers can ask
// for a check, and must leave processors for the rest of the control plane.
var slots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))

// unknown is checked when a user does not exist, so that the time of the answer
// does not tell which names are taken.
var unknown = Hash("")

// Hash returns what the database stores in place of a password.
func Hash(password string) string {
	salt := make([]byte, saltBytes)
	_, _ = rand.Read(salt) // never fails since Go 1.24
	encode := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("%s$%d$%s$%s", algorithm, iterations, encode(salt), encode(derive(password, salt, iterations)))
}

// Matches tells whether a password has this hash. An empty hash stands for a
// user that does not exist: it takes as long, and never matches.
// Nothing matches once the context is over.
func Matches(ctx context.Context, hash, password string) bool {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return false
	}
	exists := hash != ""
	if !exists {
		hash = unknown
	}
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != algorithm {
		return false
	}
	cost, costErr := strconv.Atoi(parts[1])
	salt, saltErr := base64.RawStdEncoding.DecodeString(parts[2])
	want, wantErr := base64.RawStdEncoding.DecodeString(parts[3])
	if costErr != nil || saltErr != nil || wantErr != nil || cost < 1 {
		return false
	}
	return subtle.ConstantTimeCompare(derive(password, salt, cost), want) == 1 && exists
}

func derive(password string, salt []byte, cost int) []byte {
	key, err := pbkdf2.Key(sha256.New, password, salt, cost, hashBytes)
	if err != nil {
		panic(err) // only a short key in FIPS mode fails, and hashBytes is long enough
	}
	return key
}
