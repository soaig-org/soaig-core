package pki_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/pki"
)

func generate(t *testing.T, dir string, hosts, nodes []string) {
	t.Helper()
	if err := pki.Generate(dir, hosts, nodes, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
}

// handshake returns the name that the server reads in the client certificate.
func handshake(t *testing.T, serverDir, clientDir, host string) (string, error) {
	t.Helper()
	server, err := controlPlaneTLS(serverDir)
	if err != nil {
		t.Fatal(err)
	}
	client, err := pki.Gateway{Dir: clientDir}.TLS()
	if err != nil {
		t.Fatal(err)
	}
	return shake(server, client, host)
}

func shake(server, client *tls.Config, host string) (string, error) {
	client.ServerName = host
	near, far := net.Pipe()
	defer func() { _ = near.Close() }()
	go func() {
		defer func() { _ = far.Close() }()
		_ = tls.Client(far, client).Handshake()
	}()
	conn := tls.Server(near, server)
	if err := conn.Handshake(); err != nil {
		return "", err
	}
	return conn.ConnectionState().PeerCertificates[0].Subject.CommonName, nil
}

func TestClusters(t *testing.T) {
	dir := t.TempDir()
	if err := pki.GenerateClusters(dir, []string{"payments"}, pki.DefaultLifetime); err == nil {
		t.Error("a cluster has a certificate without authority")
	}
	generate(t, dir, []string{"control-plane"}, []string{"node-1"})
	if err := pki.GenerateClusters(dir, []string{"payments"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	if name, err := handshake(t, filepath.Join(dir, "control-plane"), filepath.Join(dir, "payments"), "control-plane"); err != nil || name != "payments" {
		t.Errorf("got %q, %v", name, err)
	}
	for name, want := range map[string]bool{"payments": true, "node-1": false} {
		pair, err := tls.LoadX509KeyPair(filepath.Join(dir, name, pki.CertFile), filepath.Join(dir, name, pki.KeyFile))
		if err != nil {
			t.Fatal(err)
		}
		if got := pki.IsCluster(pair.Leaf); got != want {
			t.Errorf("%s: got %v", name, got)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pki.GenerateClusters(dir, []string{"file"}, pki.DefaultLifetime); err == nil {
		t.Error("a folder that cannot be written is ignored")
	}
}

func TestMutualTLS(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	generate(t, dir, []string{"control-plane", "127.0.0.1"}, []string{"node-1"})
	generate(t, other, []string{"control-plane"}, []string{"node-1"})
	server := filepath.Join(dir, "control-plane")

	for _, host := range []string{"control-plane", "127.0.0.1"} {
		if name, err := handshake(t, server, filepath.Join(dir, "node-1"), host); err != nil || name != "node-1" {
			t.Errorf("%s: got %q, %v", host, name, err)
		}
	}
	if _, err := handshake(t, server, filepath.Join(dir, "node-1"), "elsewhere"); err == nil {
		t.Error("the client must check the host name")
	}
	if _, err := handshake(t, server, filepath.Join(other, "node-1"), "control-plane"); err == nil {
		t.Error("a certificate of another authority must be refused")
	}

	// A node added later joins the same authority, and a renewal leaves the
	// others valid.
	generate(t, dir, []string{"control-plane"}, []string{"node-2"})
	for _, node := range []string{"node-1", "node-2"} {
		if name, err := handshake(t, server, filepath.Join(dir, node), "control-plane"); err != nil || name != node {
			t.Errorf("got %q, %v", name, err)
		}
	}
}

func TestSigningKeys(t *testing.T) {
	dir := t.TempDir()
	generate(t, dir, []string{"cp"}, []string{"node"})
	private, err := pki.LoadSigningKey(filepath.Join(dir, "control-plane", pki.SigningFile))
	if err != nil {
		t.Fatal(err)
	}
	public, err := pki.LoadVerifyingKey(filepath.Join(dir, "node", pki.VerifyingFile))
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(public, []byte("x"), ed25519.Sign(private, []byte("x"))) {
		t.Error("the keys do not match")
	}
	if _, err := os.Stat(filepath.Join(dir, "node", pki.SigningFile)); err == nil {
		t.Error("a data plane must not receive the signing key")
	}
	for _, file := range []string{"control-plane/tls.key", "control-plane/signing.key", "control-plane/encryption.key", "control-plane/ca.key", "authority/encryption.key", "authority/ca.key", "node/tls.key"} {
		info, err := os.Stat(filepath.Join(dir, file))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", file, info.Mode(), err)
		}
	}
}

func TestEncryptionKey(t *testing.T) {
	dir := t.TempDir()
	generate(t, dir, nil, []string{"node"})
	authority, copied := filepath.Join(dir, "authority", pki.EncryptionFile), filepath.Join(dir, "control-plane", pki.EncryptionFile)
	if _, err := os.Stat(authority); err == nil {
		t.Error("a key is drawn before a control plane needs it")
	}
	generate(t, dir, []string{"cp"}, nil)
	first, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	generate(t, dir, []string{"cp"}, nil)
	if second, _ := os.ReadFile(copied); string(first) != string(second) {
		t.Error("the key changed: what the database holds is lost")
	}
	if err := errors.Join(os.Remove(authority), os.Mkdir(authority, 0o700)); err != nil {
		t.Fatal(err)
	}
	if err := pki.Generate(dir, []string{"cp"}, nil, pki.DefaultLifetime); err == nil {
		t.Error("a key that cannot be read is replaced")
	}
}

func TestInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	generate(t, dir, []string{"cp"}, []string{"node"})
	node := filepath.Join(dir, "node")
	garbage := filepath.Join(dir, "garbage")
	if err := os.WriteFile(garbage, []byte("-----BEGIN X-----\nAAAA\n-----END X-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{filepath.Join(dir, "none"), "/dev/null", garbage, filepath.Join(node, pki.KeyFile), filepath.Join(node, pki.CertFile)} {
		if _, err := pki.LoadSigningKey(file); err == nil {
			t.Errorf("signing key: %s is accepted", file)
		}
		if _, err := pki.LoadVerifyingKey(file); err == nil {
			t.Errorf("verifying key: %s is accepted", file)
		}
	}

	load := func() error {
		if _, err := controlPlaneTLS(node); err == nil {
			t.Error("ServerTLS accepts a broken folder")
		}
		_, err := pki.Gateway{Dir: node}.TLS()
		return err
	}
	key := filepath.Join(node, pki.KeyFile)
	if err := os.Rename(key, key+".away"); err != nil {
		t.Fatal(err)
	}
	if load() == nil {
		t.Error("a missing key is accepted")
	}
	if err := os.Rename(key+".away", key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(node, pki.CAFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := load(); err == nil || !strings.Contains(err.Error(), "no certificate") {
		t.Errorf("got %v", err)
	}
	if err := os.Remove(filepath.Join(node, pki.CAFile)); err != nil {
		t.Fatal(err)
	}
	if load() == nil {
		t.Error("a missing authority is accepted")
	}
}

func TestGenerateFailures(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pki.Generate(filepath.Join(dir, "file"), []string{"cp"}, nil, pki.DefaultLifetime); err == nil {
		t.Error("a file is accepted as a folder")
	}
	generate(t, dir, []string{"cp"}, nil)
	for _, name := range []string{"node", "control-plane-2"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pki.Generate(dir, nil, []string{"node"}, pki.DefaultLifetime); err == nil {
		t.Error("a node that cannot be written must be reported")
	}
	if err := os.RemoveAll(filepath.Join(dir, "control-plane")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "control-plane"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pki.Generate(dir, []string{"cp"}, nil, pki.DefaultLifetime); err == nil {
		t.Error("a control plane that cannot be written must be reported")
	}
	if err := pki.Generate(dir, []string{"é"}, nil, pki.DefaultLifetime); err == nil {
		t.Error("a name that no certificate can hold is accepted")
	}
	for _, file := range []string{pki.VerifyingFile, pki.SigningFile} {
		if err := os.Remove(filepath.Join(dir, "authority", file)); err != nil {
			t.Fatal(err)
		}
	}
	// The authority must never be replaced silently: existing nodes would be cut off.
	before, _ := os.ReadFile(filepath.Join(dir, "authority", pki.CAFile))
	_ = pki.Generate(dir, []string{"cp"}, nil, pki.DefaultLifetime)
	after, _ := os.ReadFile(filepath.Join(dir, "authority", pki.CAFile))
	if string(before) != string(after) {
		t.Error("an incomplete authority was replaced")
	}
}

func TestForeignAuthority(t *testing.T) {
	dir := t.TempDir()
	generate(t, dir, []string{"cp"}, nil)
	public, private, _ := ed25519.GenerateKey(nil)
	template := &x509.Certificate{SerialNumber: big.NewInt(1)}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	for file, block := range map[string]*pem.Block{
		"ca.crt": {Type: "CERTIFICATE", Bytes: cert},
		"ca.key": {Type: "PRIVATE KEY", Bytes: key},
	} {
		if err := os.WriteFile(filepath.Join(dir, "authority", file), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pki.Generate(dir, []string{"cp"}, nil, pki.DefaultLifetime); err == nil || !strings.Contains(err.Error(), "ECDSA") {
		t.Errorf("got %v", err)
	}
}

func TestLifetime(t *testing.T) {
	dir := t.TempDir()
	lasts := func(name string) time.Duration {
		certificate, err := pki.Gateway{Dir: filepath.Join(dir, name)}.Certificate()
		if err != nil {
			t.Fatal(err)
		}
		return time.Until(certificate.NotAfter).Round(day)
	}
	if err := errors.Join(
		pki.Generate(dir, []string{"cp"}, []string{"node"}, 7*day), pki.GenerateClusters(dir, []string{"payments"}, 500*day),
	); err != nil {
		t.Fatal(err)
	}
	if lasts("control-plane") != 7*day || lasts("node") != 7*day || lasts("payments") != 500*day {
		t.Errorf("%s, %s, %s", lasts("control-plane"), lasts("node"), lasts("payments"))
	}
	// Not longer than the authority.
	if err := pki.Generate(dir, nil, []string{"node"}, 5000*day); err != nil {
		t.Fatal(err)
	}
	if lasts("node") != 3650*day {
		t.Errorf("%s", lasts("node"))
	}
}

// controlPlaneTLS is what a control plane serves with this folder.
func controlPlaneTLS(dir string) (*tls.Config, error) {
	c, err := pki.LoadControlPlane(dir)
	if err != nil {
		return nil, err
	}
	return c.TLS()
}
