package password_test

import (
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/password"
)

func TestHash(t *testing.T) {
	hash := password.Hash("correct horse battery")
	if strings.Contains(hash, "horse") || hash == password.Hash("correct horse battery") {
		t.Error("the hash is not salted")
	}
	if !password.Matches(t.Context(), hash, "correct horse battery") {
		t.Error("the right password is refused")
	}
	if password.Matches(t.Context(), hash, "wrong horse battery") {
		t.Error("a wrong password is accepted")
	}
}

func TestUnusableHashes(t *testing.T) {
	for name, hash := range map[string]string{
		"unknown user":      "",
		"other format":      "secret",
		"other cost":        "argon2id$m=1,t=1,p=1$c2FsdA$aGFzaA",
		"other algorithm":   "md5$1$c2FsdA$aGFzaA",
		"cost not a number": "pbkdf2-sha256$x$c2FsdA$aGFzaA",
		"cost of zero":      "pbkdf2-sha256$0$c2FsdA$aGFzaA",
		"broken salt":       "pbkdf2-sha256$1$!$aGFzaA",
		"broken hash":       "pbkdf2-sha256$1$c2FsdA$!",
	} {
		if password.Matches(t.Context(), hash, "") {
			t.Errorf("%s: accepted", name)
		}
	}
}

// formerHash is the one of "correct horse battery" in the versions before 0.13.0.
const formerHash = "pbkdf2-sha256$1000$c2FsdHNhbHRzYWx0c2FsdA$Cf9xjlisAEzRbMZsosxST/5+wkpfUV6uoqiZkYtP6iQ"

func TestFormerHashes(t *testing.T) {
	if !password.Former(formerHash) || password.Former(password.Hash("correct horse battery")) {
		t.Error("a former hash is not told from a new one")
	}
	if !password.Matches(t.Context(), formerHash, "correct horse battery") {
		t.Error("the right password is refused")
	}
	if password.Matches(t.Context(), formerHash, "wrong horse battery") {
		t.Error("a wrong password is accepted")
	}
}
