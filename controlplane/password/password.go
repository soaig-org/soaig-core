// Package password hashes the passwords of the users, and refuses the ones that are easy to guess.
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

	"golang.org/x/crypto/argon2"
)

const (
	argon2id = "argon2id"
	// The settings that OWASP recommends: 19 MiB of memory, two passes, one thread.
	argonMemory  = 19 * 1024
	argonPasses  = 2
	argonThreads = 1
	argonCost    = "m=19456,t=2,p=1"

	// The algorithm of the versions before 0.13.0.
	formerAlgorithm  = "pbkdf2-sha256"
	formerIterations = 600_000

	saltBytes = 16
	hashBytes = 32
)

// slots limits how many passwords are checked at the same time: strangers can ask
// for a check, and must leave processors for the rest of the control plane.
var slots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))

// Hash returns what the database stores in place of a password.
func Hash(password string) string {
	salt := make([]byte, saltBytes)
	_, _ = rand.Read(salt) // never fails since Go 1.24
	encode := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("%s$%s$%s$%s", argon2id, argonCost, encode(salt), encode(derive(password, salt)))
}

// Former tells whether a hash comes from an earlier version: Hash makes a better one.
func Former(hash string) bool { return strings.HasPrefix(hash, formerAlgorithm+"$") }

// Matches tells whether a password has this hash. An empty hash stands for a
// user that does not exist, and never matches.
// Nothing matches once the context is over.
func Matches(ctx context.Context, hash, password string) bool {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return false
	}
	want := parse(hash)
	// Both algorithms always run. Otherwise, the time of the answer would tell which names
	// are taken, as long as some hashes are former ones.
	current := derive(password, want.salt)
	former := deriveFormer(password, want.salt, want.iterations)
	switch want.algorithm {
	case argon2id:
		return subtle.ConstantTimeCompare(current, want.sum) == 1
	case formerAlgorithm:
		return subtle.ConstantTimeCompare(former, want.sum) == 1
	default:
		return false
	}
}

// parsed is a hash in parts. Its algorithm is empty when no password can match.
type parsed struct {
	algorithm  string
	iterations int
	salt, sum  []byte
}

func parse(hash string) parsed {
	unusable := parsed{iterations: formerIterations, salt: make([]byte, saltBytes)}
	parts := strings.Split(hash, "$")
	if len(parts) != 4 {
		return unusable
	}
	salt, saltErr := base64.RawStdEncoding.DecodeString(parts[2])
	sum, sumErr := base64.RawStdEncoding.DecodeString(parts[3])
	if saltErr != nil || sumErr != nil {
		return unusable
	}
	found := parsed{algorithm: parts[0], iterations: formerIterations, salt: salt, sum: sum}
	if found.algorithm == argon2id && parts[1] == argonCost {
		return found
	}
	iterations, err := strconv.Atoi(parts[1])
	if found.algorithm != formerAlgorithm || err != nil || iterations < 1 {
		return unusable
	}
	found.iterations = iterations
	return found
}

func derive(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, argonPasses, argonMemory, argonThreads, hashBytes)
}

func deriveFormer(password string, salt []byte, iterations int) []byte {
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, hashBytes)
	if err != nil {
		panic(err) // only a short key in FIPS mode fails, and hashBytes is long enough
	}
	return key
}
