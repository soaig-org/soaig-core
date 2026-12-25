package pki_test

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/soaig-org/soaig-core/internal/pki"
)

func certificate(t *testing.T, dir, name string) *x509.Certificate {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, name, pki.CertFile))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(content)
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func revocations(t *testing.T, dir string) *pki.Revocations {
	t.Helper()
	r, err := pki.LoadRevocations(filepath.Join(dir, "control-plane"))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func revoke(t *testing.T, dir string, names ...string) {
	t.Helper()
	if err := pki.Revoke(dir, names); err != nil {
		t.Fatal(err)
	}
}

func replace(t *testing.T, content string, path ...string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(path...), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRevoke(t *testing.T) {
	dir := t.TempDir()
	generate(t, dir, []string{"cp"}, []string{"stolen", "node", "late"})
	followed := revocations(t, dir)
	first := certificate(t, dir, "stolen")
	generate(t, dir, nil, []string{"stolen"}) // the first one is still valid
	second := certificate(t, dir, "stolen")

	revoke(t, dir, "stolen")
	generate(t, dir, []string{"cp"}, []string{"stolen"})
	if err := followed.Reload(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		certificate *x509.Certificate
		want        bool
	}{
		"renewed before":     {first, true},
		"in use":             {second, true},
		"issued after":       {certificate(t, dir, "stolen"), false},
		"another data plane": {certificate(t, dir, "node"), false},
	} {
		if got := followed.Revoked(c.certificate); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
	}

	// The list grows, and a new folder of the control plane receives it.
	late := certificate(t, dir, "late")
	revoke(t, dir, "late")
	revoke(t, dir, "late")
	if err := os.RemoveAll(filepath.Join(dir, "control-plane")); err != nil {
		t.Fatal(err)
	}
	generate(t, dir, []string{"cp"}, nil)
	if r := revocations(t, dir); !r.Revoked(first) || !r.Revoked(late) {
		t.Error("the list lost a certificate")
	}
}

// An authority of a previous version did not keep what it issued.
func TestRevokeWithoutHistory(t *testing.T) {
	dir := t.TempDir()
	generate(t, dir, []string{"cp"}, []string{"node"})
	if err := os.Remove(filepath.Join(dir, pki.AuthorityDir, "issued.pem")); err != nil {
		t.Fatal(err)
	}
	revoke(t, dir, "node")
	if !revocations(t, dir).Revoked(certificate(t, dir, "node")) {
		t.Error("the certificate is not revoked")
	}
}

func TestRevokeFailures(t *testing.T) {
	dir := t.TempDir()
	if err := pki.Revoke(dir, nil); err != nil {
		t.Error(err)
	}
	if err := pki.Revoke(dir, []string{"node"}); err == nil {
		t.Error("there is no authority")
	}
	generate(t, dir, []string{"cp"}, []string{"node"})
	if err := pki.Revoke(dir, []string{"nobody"}); err == nil {
		t.Error("an unknown name is accepted")
	}
	issued := filepath.Join(dir, pki.AuthorityDir, "issued.pem")
	replace(t, "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", issued)
	if err := pki.Revoke(dir, []string{"node"}); err == nil {
		t.Error("a damaged history is accepted")
	}
	if err := os.Remove(issued); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(issued, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := pki.Revoke(dir, []string{"node"}); err == nil {
		t.Error("an unreadable history is accepted")
	}
	if err := pki.Generate(dir, nil, []string{"node"}, pki.DefaultLifetime); err == nil {
		t.Error("a certificate that is not remembered is issued")
	}
	replace(t, "damaged", dir, pki.AuthorityDir, pki.RevokedFile)
	if err := pki.Revoke(dir, []string{"node"}); err == nil {
		t.Error("a damaged list is replaced")
	}
}

func TestDamagedRevocations(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, other} {
		generate(t, d, []string{"cp"}, []string{"node"})
		revoke(t, d, "node")
	}
	r, node := revocations(t, dir), certificate(t, dir, "node")
	if r.Revoked(certificate(t, other, "node")) {
		t.Error("a certificate of another authority is in the list")
	}
	foreign, err := os.ReadFile(filepath.Join(other, "control-plane", pki.RevokedFile))
	if err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(dir, "control-plane")
	good, err := os.ReadFile(filepath.Join(control, pki.RevokedFile))
	if err != nil {
		t.Fatal(err)
	}
	refused := func(what string) {
		t.Helper()
		if r.Reload() == nil || !r.Revoked(node) {
			t.Errorf("%s: the list is not kept", what)
		}
	}
	for what, content := range map[string]string{
		"not PEM": "damaged", "not a list": "-----BEGIN X509 CRL-----\nAAAA\n-----END X509 CRL-----\n", "another authority": string(foreign),
	} {
		replace(t, content, control, pki.RevokedFile)
		refused(what)
		if _, err := pki.LoadRevocations(control); err == nil {
			t.Errorf("%s: accepted at the start", what)
		}
	}
	if err := os.Remove(filepath.Join(control, pki.RevokedFile)); err != nil {
		t.Fatal(err)
	}
	refused("no file")
	replace(t, string(good), control, pki.RevokedFile)
	replace(t, "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", control, pki.CAFile)
	refused("damaged authority")
	if err := os.Remove(filepath.Join(control, pki.CAFile)); err != nil {
		t.Fatal(err)
	}
	refused("no authority")
}
