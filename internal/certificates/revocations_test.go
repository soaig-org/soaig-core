package certificates_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/testcert"
)

func TestParseRevocations(t *testing.T) {
	root, other := testcert.NewAuthority(t, "Root", nil), testcert.NewAuthority(t, "Other", nil)
	middle := testcert.NewAuthority(t, "Middle", root)
	leaf, _ := middle.Issue(t, tomorrow, "client")
	first, second := root.Revoke(t, middle.PEM), middle.Revoke(t, leaf)
	if text, err := certificates.ParseRevocations("# ours\n"+first+"\n"+second, middle.PEM+root.PEM); err != nil || text != first+second {
		t.Errorf("got %q, %v", text, err)
	}
	for name, test := range map[string]struct {
		content string
		want    error
	}{
		"empty":             {"", certificates.ErrNoRevocations},
		"a certificate":     {first + leaf, certificates.ErrNoRevocations},
		"damaged":           {"-----BEGIN X509 CRL-----\nAAAA\n-----END X509 CRL-----\n", certificates.ErrNoRevocations},
		"unknown authority": {first + second, certificates.ErrForeignRevocations},
		// Its name does not make it the authority.
		"same name": {testcert.NewAuthority(t, "Root", nil).Revoke(t, leaf), certificates.ErrForeignRevocations},
		"too large": {first + strings.Repeat("#", certificates.MaxRevocations), certificates.ErrTooManyRevocations},
	} {
		if _, err := certificates.ParseRevocations(test.content, root.PEM+other.PEM); !errors.Is(err, test.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
