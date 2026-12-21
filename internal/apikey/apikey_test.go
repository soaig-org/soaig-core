package apikey_test

import (
	"regexp"
	"testing"

	"github.com/soaig-org/soaig-core/internal/apikey"
)

func TestGenerate(t *testing.T) {
	key, hash := apikey.Generate()
	if !regexp.MustCompile(`^soaig_[A-Za-z0-9_-]{43}$`).MatchString(key) {
		t.Errorf("unexpected key format: %d characters", len(key))
	}
	if hash != apikey.Hash(key) {
		t.Error("the hash is not the one of the key")
	}
	if other, _ := apikey.Generate(); other == key {
		t.Error("two keys are equal")
	}
	if got := apikey.Hash("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("got %s", got)
	}
}
