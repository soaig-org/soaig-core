package pki_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/pki"
)

const day = 24 * time.Hour

// shift moves the dates of the certificate in file, signed again with the key of the
// authority. It plays the time that passes.
func shift(t *testing.T, root, file string, start, end time.Duration) {
	t.Helper()
	reissue(t, root, file, func(c *x509.Certificate) {
		c.NotBefore, c.NotAfter = time.Now().Add(start), time.Now().Add(end)
	})
}

// reissue changes the certificate in file, signed again with the key of the authority.
func reissue(t *testing.T, root, file string, change func(*x509.Certificate)) {
	t.Helper()
	authority, err := tls.LoadX509KeyPair(filepath.Join(root, "authority", "ca.crt"), filepath.Join(root, "authority", "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	block, rest := pem.Decode(content)
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	change(certificate)
	der, err := x509.CreateCertificate(rand.Reader, certificate, authority.Leaf, certificate.PublicKey, authority.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	content = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), rest...)
	if err := os.WriteFile(file, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

type renewal struct {
	dir     string
	gateway pki.Gateway
}

func write(name string, content []byte) error { return os.WriteFile(name, content, 0o600) }

func setup(t *testing.T) renewal {
	t.Helper()
	dir := t.TempDir()
	generate(t, dir, []string{"cp"}, []string{"node"})
	return renewal{dir: dir, gateway: pki.Gateway{Dir: filepath.Join(dir, "node"), State: t.TempDir(), Write: write}}
}

func (r renewal) controlPlane(t *testing.T) *pki.ControlPlane {
	t.Helper()
	c, err := pki.LoadControlPlane(filepath.Join(r.dir, "control-plane"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (r renewal) current(t *testing.T) *x509.Certificate {
	t.Helper()
	certificate, err := r.gateway.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	return certificate
}

// ask plays the connection between both.
func (r renewal) ask(t *testing.T, c *pki.ControlPlane) func([]byte) ([]byte, []byte, error) {
	t.Helper()
	return func(request []byte) ([]byte, []byte, error) { return renewWith(c, r.current(t), request) }
}

func renewWith(c *pki.ControlPlane, current *x509.Certificate, der []byte) ([]byte, []byte, error) {
	request, err := pki.ParseRequest(der)
	if err != nil {
		return nil, nil, err
	}
	return c.Renew(current, request)
}

func (r renewal) renew(t *testing.T, want bool) {
	t.Helper()
	if renewed, err := r.gateway.Renew(r.ask(t, r.controlPlane(t))); renewed != want || err != nil {
		t.Fatalf("%v, %v", renewed, err)
	}
}

// meet opens a connection between the gateway and the control plane.
func (r renewal) meet(t *testing.T) error {
	t.Helper()
	server, err := r.controlPlane(t).TLS()
	if err != nil {
		return err
	}
	client, err := r.gateway.TLS()
	if err != nil {
		return err
	}
	_, err = shake(server, client, "cp")
	return err
}

func TestRenewedGateway(t *testing.T) {
	r := setup(t)
	given := filepath.Join(r.gateway.Dir, pki.CertFile)
	r.renew(t, false) // too early
	shift(t, r.dir, given, -200*day, 165*day)
	first := r.current(t)
	if got := r.gateway.Replaced(); got != nil {
		t.Errorf("nothing is renewed, and %s is replaced", got.Subject)
	}
	r.renew(t, true)
	second := r.current(t)
	if got := r.gateway.Replaced(); got == nil || !got.Equal(first) {
		t.Errorf("got %v", got)
	}
	if got := (pki.Gateway{Dir: "/nowhere", State: "/nowhere"}).Replaced(); got != nil {
		t.Errorf("got %v", got)
	}
	if second.Subject.String() != first.Subject.String() || second.Equal(first) || time.Until(second.NotAfter).Round(day) != 365*day {
		t.Errorf("%s, until %s", second.Subject, second.NotAfter)
	}
	// The files of the administrator are too old now.
	shift(t, r.dir, given, -366*day, -day)
	if err := r.meet(t); err != nil {
		t.Error(err)
	}
	// The next one follows the renewed one.
	shift(t, r.dir, filepath.Join(r.gateway.State, "gateway.pem"), -300*day, 65*day)
	r.renew(t, true)
	if third := r.current(t); time.Until(third.NotAfter).Round(day) != 365*day {
		t.Errorf("until %s", third.NotAfter)
	}

	// Whoever revokes the gateway only knows its first certificate.
	if err := pki.Revoke(r.dir, []string{"node"}); err != nil {
		t.Fatal(err)
	}
	revocations, err := pki.LoadRevocations(filepath.Join(r.dir, "control-plane"))
	if err != nil {
		t.Fatal(err)
	}
	if !revocations.Revoked(r.current(t)) {
		t.Error("a revoked gateway comes back with a renewed certificate")
	}
	// The administrator gives another one later: it wins, and it is not revoked.
	shift(t, r.dir, filepath.Join(r.gateway.State, "gateway.pem"), -day, 364*day)
	generate(t, r.dir, nil, []string{"node"})
	if got := r.current(t); len(got.URIs) != 0 || revocations.Revoked(got) {
		t.Errorf("%v is used", got.URIs)
	}
}

func TestRenewedControlPlane(t *testing.T) {
	r := setup(t)
	file := filepath.Join(r.dir, "control-plane", pki.CertFile)
	c := r.controlPlane(t)
	lasts := func() time.Duration {
		certificate, err := c.Certificate()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(certificate.DNSNames, []string{"cp", pki.ControlPlaneName}) {
			t.Errorf("names: %v", certificate.DNSNames)
		}
		return time.Until(certificate.NotAfter).Round(day)
	}
	shift(t, r.dir, file, -100*day, 265*day)
	if got := lasts(); got != 265*day {
		t.Errorf("renewed too early: %s", got)
	}
	shift(t, r.dir, file, -366*day, -day)
	if got := lasts(); got != 365*day {
		t.Errorf("not renewed: %s", got)
	}
	first, _ := c.Certificate()
	if second, _ := c.Certificate(); !first.Equal(second) {
		t.Error("each connection draws a certificate")
	}
	if err := r.meet(t); err != nil {
		t.Error(err)
	}
	if err := os.Remove(filepath.Join(r.dir, "control-plane", pki.KeyFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Certificate(); err == nil {
		t.Error("a missing key is ignored")
	}
}

// The authority itself ends after ten years. It lasts longer, with the same key.
func TestExtendedAuthority(t *testing.T) {
	r := setup(t)
	authority := filepath.Join(r.dir, "authority", pki.CAFile)
	shift(t, r.dir, authority, -3000*day, 650*day)
	old, err := os.ReadFile(authority)
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"control-plane", "node"} {
		if err := os.WriteFile(filepath.Join(r.dir, folder, pki.CAFile), old, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.meet(t); err != nil {
		t.Errorf("with the previous authority: %v", err)
	}
	shift(t, r.dir, filepath.Join(r.gateway.Dir, pki.CertFile), -200*day, 165*day)
	r.renew(t, true)

	// The end of the previous one.
	shift(t, r.dir, authority, -3651*day, -day)
	old, err = os.ReadFile(authority)
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"control-plane", "node"} {
		if err := os.WriteFile(filepath.Join(r.dir, folder, pki.CAFile), old, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.meet(t); err != nil {
		t.Errorf("after its end: %v", err)
	}

	// soaigctl certs saves the longer one.
	generate(t, r.dir, nil, []string{"other"})
	block, _ := pem.Decode(must(os.ReadFile(authority)))
	saved := must(x509.ParseCertificate(block.Bytes))
	if time.Until(saved.NotAfter).Round(day) != 3650*day {
		t.Errorf("until %s", saved.NotAfter)
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func TestRenewalWithoutAuthority(t *testing.T) {
	r := setup(t)
	if err := os.Remove(filepath.Join(r.dir, "control-plane", "ca.key")); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"control-plane", "node"} {
		shift(t, r.dir, filepath.Join(r.dir, folder, pki.CertFile), -200*day, 165*day)
	}
	c := r.controlPlane(t)
	if certificate, err := c.Certificate(); err != nil || time.Until(certificate.NotAfter).Round(day) != 165*day {
		t.Errorf("%v, %v", certificate, err)
	}
	if _, err := r.gateway.Renew(r.ask(t, c)); !errors.Is(err, pki.ErrNoAuthority) {
		t.Errorf("got %v", err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "control-plane", "ca.key"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pki.LoadControlPlane(filepath.Join(r.dir, "control-plane")); err == nil {
		t.Error("a damaged key is ignored")
	}
}

func TestRefusedRequests(t *testing.T) {
	r, other := setup(t), setup(t)
	c := r.controlPlane(t)
	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	good := must(x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key))
	forged := append([]byte{}, good...)
	forged[len(forged)-1] ^= 1
	for name, request := range map[string][]byte{"garbage": []byte("x"), "forged": forged} {
		if _, _, err := renewWith(c, r.current(t), request); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, _, err := renewWith(c, other.current(t), good); err == nil || !strings.Contains(err.Error(), "another authority") {
		t.Errorf("got %v", err)
	}
	// Such a control plane keeps its own certificate too.
	for _, file := range []string{pki.CertFile, pki.KeyFile} {
		if err := os.Rename(filepath.Join(other.dir, "control-plane", file), filepath.Join(r.dir, "control-plane", file)); err != nil {
			t.Fatal(err)
		}
	}
	shift(t, other.dir, filepath.Join(r.dir, "control-plane", pki.CertFile), -200*day, 165*day)
	if certificate, err := c.Certificate(); err != nil || time.Until(certificate.NotAfter).Round(day) != 165*day {
		t.Errorf("%v, %v", certificate, err)
	}
}

func TestRefusedAnswers(t *testing.T) {
	r, other := setup(t), setup(t)
	generate(t, r.dir, nil, []string{"neighbor"})
	neighbor := must(pki.Gateway{Dir: filepath.Join(r.dir, "neighbor")}.Certificate())
	shift(t, r.dir, filepath.Join(r.gateway.Dir, pki.CertFile), -200*day, 165*day)
	before := r.current(t)
	ask := r.ask(t, r.controlPlane(t))
	foreign := must(os.ReadFile(filepath.Join(other.dir, "authority", pki.CAFile)))
	damaged := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("x")})
	replace := func(authority []byte) func([]byte) ([]byte, []byte, error) {
		return func(request []byte) ([]byte, []byte, error) {
			cert, _, err := ask(request)
			return cert, authority, err
		}
	}
	for name, answer := range map[string]func([]byte) ([]byte, []byte, error){
		"another name": func(request []byte) ([]byte, []byte, error) { return renewWith(r.controlPlane(t), neighbor, request) },
		"another key": func([]byte) ([]byte, []byte, error) {
			key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
			return ask(must(x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)))
		},
		"no authority": replace(nil), "a damaged authority": replace(damaged), "another authority": replace(foreign),
	} {
		if renewed, err := r.gateway.Renew(answer); renewed || err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if !r.current(t).Equal(before) {
		t.Error("the certificate changed")
	}
	r.gateway.Write = func(string, []byte) error { return errors.New("the disk is full") }
	if _, err := r.gateway.Renew(ask); err == nil || !r.current(t).Equal(before) {
		t.Errorf("got %v", err)
	}
	if err := os.Remove(filepath.Join(r.gateway.Dir, pki.CAFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gateway.Renew(ask); err == nil {
		t.Error("a missing authority is ignored")
	}
	if _, err := r.gateway.Certificate(); err == nil {
		t.Error("a missing authority is ignored")
	}
}

func TestAnonymousTLS(t *testing.T) {
	r := setup(t)
	if _, err := pki.AnonymousTLS(r.gateway.Dir); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(filepath.Join(r.gateway.Dir, pki.CAFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pki.AnonymousTLS(r.gateway.Dir); err == nil {
		t.Error("an empty authority is accepted")
	}
	if _, err := pki.AnonymousTLS(t.TempDir()); err == nil {
		t.Error("a missing authority is accepted")
	}
}
