package certificates_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/testcert"
)

var tomorrow = time.Now().Add(24 * time.Hour)

func parse(t *testing.T, content string) *certificates.Certificate {
	t.Helper()
	c, err := certificates.Parse(content)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestParse(t *testing.T) {
	leaf, key := testcert.New(t, tomorrow, "Shop.example.com", "www.example.com")
	authority, other := testcert.New(t, tomorrow, "ca")
	c := parse(t, "Bag Attributes\n"+leaf+"\n# authority\n"+authority)
	if c.Chain != leaf+authority {
		t.Errorf("got %s", c.Chain)
	}
	if err := c.Check(time.Now()); err != nil {
		t.Error(err)
	}
	d := c.Describe()
	if !slices.Equal(d.Names, []string{"shop.example.com", "www.example.com"}) || d.Issuer != "Test CA" || len(d.Fingerprint) != 64 || d.NotAfter.Unix() != tomorrow.Unix() {
		t.Errorf("%+v", d)
	}
	if kept, err := c.ParseKey(key); err != nil || !strings.HasPrefix(string(kept), "-----BEGIN PRIVATE") {
		t.Errorf("%s, %v", kept, err)
	}
	if _, err := c.ParseKey(other); !errors.Is(err, certificates.ErrMismatch) {
		t.Errorf("got %v", err)
	}
	for _, wrong := range []string{"", leaf, "-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n-----END ENCRYPTED PRIVATE KEY-----\n"} {
		if _, err := c.ParseKey(wrong); !errors.Is(err, certificates.ErrNoKey) {
			t.Errorf("%q: %v", wrong, err)
		}
	}
	for _, wrong := range []string{"", "x", key, leaf + key, "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"} {
		if _, err := certificates.Parse(wrong); !errors.Is(err, certificates.ErrNoCertificate) {
			t.Errorf("%q: %v", wrong, err)
		}
	}
}

func TestCheck(t *testing.T) {
	expired, _ := testcert.New(t, time.Now().Add(-time.Minute), "a.test")
	if err := parse(t, expired).Check(time.Now()); !errors.Is(err, certificates.ErrExpired) {
		t.Errorf("got %v", err)
	}
	nameless, _ := testcert.New(t, tomorrow)
	if err := parse(t, nameless).Check(time.Now()); !errors.Is(err, certificates.ErrNoHost) {
		t.Errorf("got %v", err)
	}
}

func TestServes(t *testing.T) {
	for _, test := range []struct{ names, hosts, want string }{
		{"a.test", "a.test", "a.test"},
		{"a.test b.test", "a.test c.test", "a.test"},
		{"*.a.test", "x.a.test y.a.test", "x.a.test y.a.test"},
		{"*.a.test", "a.test x.y.a.test *.y.a.test", ""},
		{"*.a.test", "*.a.test", "*.a.test"},
		{"a.test x.a.test *.y.a.test", "*.a.test", "*.y.a.test x.a.test"},
		{"*.a.test x.a.test", "x.a.test", "x.a.test"},
		{"xa.test", "*.a.test", ""},
		{"a.test", "", ""},
	} {
		content, _ := testcert.New(t, tomorrow, strings.Fields(test.names)...)
		if got := strings.Join(parse(t, content).Serves(strings.Fields(test.hosts)), " "); got != test.want {
			t.Errorf("%s for %s: got %q, want %q", test.names, test.hosts, got, test.want)
		}
	}
}
