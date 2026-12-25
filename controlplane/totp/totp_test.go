package totp_test

import (
	"net/url"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/totp"
)

// The examples of RFC 6238, appendix B, cut to six digits.
func TestCode(t *testing.T) {
	secret := []byte("12345678901234567890")
	for second, want := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130",
	} {
		if got := totp.Code(secret, second/30); got != want {
			t.Errorf("at %d: got %s, want %s", second, got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	secret, now := totp.NewSecret(), time.Unix(1_800_000_000, 0)
	current := now.Unix() / 30
	for step, want := range map[int64]bool{current - 2: false, current - 1: true, current: true, current + 1: true, current + 2: false} {
		got, valid := totp.Check(secret, totp.Code(secret, step), now)
		if valid != want || valid && got != step {
			t.Errorf("step %+d: got %d, %v", step-current, got, valid)
		}
	}
	if _, valid := totp.Check(secret, "", now); valid {
		t.Error("no code is accepted")
	}
}

func TestURI(t *testing.T) {
	address, err := url.Parse(totp.URI([]byte("12345678901234567890"), "Soaig", "ada@soaig.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if address.Scheme != "otpauth" || address.Host != "totp" || address.Path != "/Soaig:ada@soaig.example.com" ||
		address.Query().Get("secret") != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" || address.Query().Get("issuer") != "Soaig" {
		t.Errorf("got %s", address)
	}
}
