package password_test

import (
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/password"
)

func TestGuessable(t *testing.T) {
	for given, guessable := range map[string]bool{
		"Password123456!":             true,
		"P@ssw0rd-P@ssw0rd":           true,
		"MotDePasse2026!":             true,
		"azertyuiop1234567":           true,
		"Soaig-admin-2026":            true,
		"aaaaaaaaaaaaaaaa":            true,
		"abcdefghijklmnop":            true,
		"xk7xk7xk7xk7xk7xk7":          true,
		"Alice.Martin2026":            true,
		"correct horse battery":       false,
		"kT9#vLq2wR8z":                false,
		"mon vélo rouge a deux pneus": false,
		"the admin likes blue cheese": false,
	} {
		if password.Guessable(given, "alice", "Martin", "alice@example.com") != guessable {
			t.Errorf("%q: guessable should be %t", given, guessable)
		}
	}
}

func TestShortNamesDoNotCount(t *testing.T) {
	if password.Guessable("blue otter in a lake", "o", "al") {
		t.Error("a name of two letters makes a password guessable")
	}
}
