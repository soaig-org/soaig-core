package pki_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/pki"
)

func unused() error { return nil }

func newControlPlane(t *testing.T) (*pki.ControlPlane, string) {
	t.Helper()
	dir := t.TempDir()
	if created, err := pki.CreateControlPlane(dir, unused); !created || err != nil {
		t.Fatalf("%v, %v", created, err)
	}
	return must(pki.LoadControlPlane(dir)), dir
}

func TestCreateControlPlane(t *testing.T) {
	_, dir := newControlPlane(t)
	before := must(os.ReadFile(filepath.Join(dir, "ca.key")))
	created, err := pki.CreateControlPlane(dir, func() error { return errors.New("asked for nothing") })
	if created || err != nil || !slices.Equal(before, must(os.ReadFile(filepath.Join(dir, "ca.key")))) {
		t.Errorf("the keys are replaced: %v, %v", created, err)
	}
	for _, file := range []string{"ca.key", "tls.key", "signing.key", "encryption.key"} {
		if info, err := os.Stat(filepath.Join(dir, file)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", file, info, err)
		}
	}

	refused := errors.New("used")
	empty := t.TempDir()
	if _, err := pki.CreateControlPlane(empty, func() error { return refused }); !errors.Is(err, refused) {
		t.Errorf("got %v", err)
	}
	if left := must(os.ReadDir(empty)); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	file := filepath.Join(empty, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{file, "/proc/nowhere"} {
		if created, err := pki.CreateControlPlane(dir, unused); created || err == nil {
			t.Errorf("%s: %v, %v", dir, created, err)
		}
	}
}

// member joins, as the synchronization server and the agent do.
func member(t *testing.T, c *pki.ControlPlane, dir, name string, cluster bool) pki.Gateway {
	t.Helper()
	gateway := pki.Gateway{Dir: "/nowhere", State: t.TempDir(), Write: write}
	if gateway.Member() || gateway.Cluster() != "" {
		t.Error("a new gateway has a certificate")
	}
	token := must(c.JoinToken())
	joining := gateway.Join()
	request := must(pki.ParseRequest(joining.Request()))
	cert, authority, err := c.Join(name, cluster, request)
	if err != nil {
		t.Fatal(err)
	}
	verifying := must(os.ReadFile(filepath.Join(dir, pki.VerifyingFile)))
	if err := joining.Accept(token, pki.Membership{Certificate: cert, Authority: authority, VerifyingKeys: verifying}); err != nil {
		t.Fatal(err)
	}
	if !gateway.Member() {
		t.Error("the gateway has no certificate")
	}
	return gateway
}

func TestJoin(t *testing.T) {
	c, dir := newControlPlane(t)
	server := must(c.TLS())

	client := must(pki.Gateway{}.Join().TLS(must(c.JoinToken())))
	if client.ServerName != pki.ControlPlaneName {
		t.Errorf("got %q", client.ServerName)
	}
	if err := meetAnonymously(server, client); err != nil {
		t.Errorf("the token does not lead to its control plane: %v", err)
	}
	stranger, _ := newControlPlane(t)
	if err := meetAnonymously(server, must(pki.Gateway{}.Join().TLS(must(stranger.JoinToken())))); err == nil {
		t.Error("the token of another control plane is trusted")
	}

	gateway := member(t, c, dir, "edge", false)
	config := must(gateway.TLS())
	if name, err := shake(server, config, config.ServerName); err != nil || name != "edge" || gateway.Cluster() != "" {
		t.Errorf("got %q, %v", name, err)
	}
	if _, err := gateway.VerifyingKeys(); err != nil {
		t.Error(err)
	}
	if got := member(t, c, dir, "payments", true); got.Cluster() != "payments" {
		t.Errorf("got %q", got.Cluster())
	}

	// It renews like any other one.
	shift(t, rooted(t, dir), filepath.Join(gateway.State, "gateway.pem"), -200*day, 165*day)
	before := must(gateway.Certificate())
	renewed, err := gateway.Renew(func(request []byte) ([]byte, []byte, error) { return renewWith(c, before, request) })
	if after := must(gateway.Certificate()); !renewed || err != nil || after.Equal(before) || pki.Line(after) != pki.Line(before) {
		t.Errorf("%v, %v", renewed, err)
	}
	shift(t, rooted(t, dir), filepath.Join(gateway.State, "gateway.pem"), -200*day, -time.Hour)
	if gateway.Member() {
		t.Error("an expired certificate counts")
	}
}

// rooted gives the keys of a control plane the place that shift expects.
func rooted(t *testing.T, dir string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Symlink(dir, filepath.Join(root, "authority")); err != nil {
		t.Fatal(err)
	}
	return root
}

func meetAnonymously(server, client *tls.Config) error {
	listener, err := tls.Listen("tcp", "127.0.0.1:0", server)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	go func() {
		if conn, err := listener.Accept(); err == nil {
			_ = conn.(*tls.Conn).Handshake()
			_ = conn.Close()
		}
	}()
	conn, err := tls.Dial("tcp", listener.Addr().String(), client)
	if err != nil {
		return err
	}
	return conn.Close()
}

func TestGivenFilesWin(t *testing.T) {
	r := setup(t)
	if !r.gateway.Member() || r.gateway.Cluster() != "" {
		t.Error("the files of the gateway do not count")
	}
	if config := must(r.gateway.TLS()); config.ServerName != "" {
		t.Error("the name of the control plane is not the one of its address")
	}
	if _, err := r.gateway.VerifyingKeys(); err != nil {
		t.Error(err)
	}
	if err := pki.GenerateClusters(r.dir, []string{"payments"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	// It must still say which cluster it belongs to.
	if got := (pki.Gateway{Dir: filepath.Join(r.dir, "payments")}).Cluster(); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestBadTokens(t *testing.T) {
	joining := pki.Gateway{}.Join()
	for _, token := range []string{
		"", "soaig_join_", "soaig_join_*", "soaig_other",
		"soaig_join_" + base64.RawURLEncoding.EncodeToString(make([]byte, 40)),
		"soaig_join_" + base64.RawURLEncoding.EncodeToString(make([]byte, 97)),
		"soaig_join_" + base64.RawURLEncoding.EncodeToString(make([]byte, 129)),
	} {
		if _, err := joining.TLS(token); err == nil {
			t.Errorf("%q is accepted", token)
		}
		if err := joining.Accept(token, pki.Membership{}); err == nil {
			t.Errorf("%q is accepted with an answer", token)
		}
	}
}

func TestRefusedMembership(t *testing.T) {
	c, dir := newControlPlane(t)
	stranger, _ := newControlPlane(t)
	verifying := must(os.ReadFile(filepath.Join(dir, pki.VerifyingFile)))
	token := must(c.JoinToken())
	failure := errors.New("disk full")
	for name, test := range map[string]struct {
		signer    *pki.ControlPlane
		verifying []byte
		write     func(string, []byte) error
	}{
		"another authority": {stranger, verifying, write},
		"no key":            {c, nil, write},
		"a full disk":       {c, verifying, func(string, []byte) error { return failure }},
	} {
		gateway := pki.Gateway{Dir: "/nowhere", State: t.TempDir(), Write: test.write}
		joining := gateway.Join()
		cert, authority, err := test.signer.Join("edge", false, must(pki.ParseRequest(joining.Request())))
		if err != nil {
			t.Fatal(err)
		}
		if err := joining.Accept(token, pki.Membership{Certificate: cert, Authority: authority, VerifyingKeys: test.verifying}); err == nil || gateway.Member() {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestJoinWithoutOurAuthority(t *testing.T) {
	r := setup(t)
	folder := filepath.Join(r.dir, "control-plane")
	if err := os.Remove(filepath.Join(folder, "ca.key")); err != nil {
		t.Fatal(err)
	}
	c := r.controlPlane(t)
	request := must(pki.ParseRequest(r.gateway.Join().Request()))
	if _, err := c.JoinToken(); !errors.Is(err, pki.ErrNoAuthority) {
		t.Errorf("got %v", err)
	}
	if _, _, err := c.Join("edge", false, request); !errors.Is(err, pki.ErrNoAuthority) {
		t.Errorf("got %v", err)
	}

	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Ours"}, NotAfter: time.Now().Add(9 * 365 * day), IsCA: true, BasicConstraintsValid: true,
	}
	for file, block := range map[string]*pem.Block{
		"ca.crt": {Type: "CERTIFICATE", Bytes: must(x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key))},
		"ca.key": {Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(key))},
	} {
		if err := os.WriteFile(filepath.Join(folder, file), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c = r.controlPlane(t)
	if _, err := c.JoinToken(); !errors.Is(err, pki.ErrForeignAuthority) {
		t.Errorf("got %v", err)
	}
	if err := os.Remove(filepath.Join(folder, "tls.crt")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Join("edge", false, request); err == nil {
		t.Error("a control plane without certificate signs one")
	}
}

// A control plane of the first versions has a certificate without the common name.
func TestOldControlPlaneTakesTheCommonName(t *testing.T) {
	r := setup(t)
	file := filepath.Join(r.dir, "control-plane", "tls.crt")
	reissue(t, r.dir, file, func(c *x509.Certificate) { c.DNSNames = []string{"cp"} })
	shown := must(r.controlPlane(t).Certificate())
	if !slices.Equal(shown.DNSNames, []string{"cp", pki.ControlPlaneName}) {
		t.Errorf("got %v", shown.DNSNames)
	}
	if err := r.meet(t); err != nil {
		t.Error(err)
	}
}

func TestRemovedLines(t *testing.T) {
	c, dir := newControlPlane(t)
	removed, other := must(member(t, c, dir, "edge", false).Certificate()), must(member(t, c, dir, "edge", false).Certificate())
	list := must(pki.LoadRevocations(dir))
	list.Refuse([]string{pki.Line(removed)})
	if !list.Revoked(removed) || list.Revoked(other) {
		t.Error("the wrong certificate is refused")
	}
	if !strings.EqualFold(pki.Line(removed), removed.SerialNumber.Text(16)) {
		t.Errorf("got %s", pki.Line(removed))
	}
}
