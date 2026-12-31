package pki_test

import (
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/pki"
)

func private(key crypto.PrivateKey) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(key))})
}

// formerAuthority writes the keys that a version before 0.13.0 created, on the curve P-256.
func formerAuthority(t *testing.T, dir string) {
	t.Helper()
	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	template := &x509.Certificate{
		SerialNumber: must(rand.Prime(rand.Reader, 64)), Subject: pkix.Name{CommonName: "Soaig CA"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(3650 * day),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	_, signing, _ := ed25519.GenerateKey(rand.Reader)
	folder := filepath.Join(dir, "authority")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"ca.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: must(x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key))}),
		"ca.key": private(key), pki.SigningFile: private(signing), pki.VerifyingFile: pki.SigningKeys{signing}.Verifying().Encode(),
	} {
		if err := write(filepath.Join(folder, name), content); err != nil {
			t.Fatal(err)
		}
	}
}

func curve(t *testing.T, public any) elliptic.Curve {
	t.Helper()
	key, ok := public.(*ecdsa.PublicKey)
	if !ok {
		t.Fatalf("%T is not an ECDSA key", public)
	}
	return key.Curve
}

func TestKeysAreOnP384(t *testing.T) {
	c, dir := newControlPlane(t)
	joined := must(member(t, c, dir, "edge", false).Certificate())
	authority, _ := pem.Decode(must(os.ReadFile(filepath.Join(dir, pki.CAFile))))
	for name, public := range map[string]any{
		"authority": must(x509.ParseCertificate(authority.Bytes)).PublicKey, "control plane": must(c.Certificate()).PublicKey,
		"gateway": joined.PublicKey, "signature": must(pki.LoadSigningKeys(filepath.Join(dir, pki.SigningFile)))[0].Public(),
	} {
		if curve(t, public) != elliptic.P384() {
			t.Errorf("%s: %s", name, curve(t, public).Params().Name)
		}
	}
}

func TestAnInstallationOfAFormerVersion(t *testing.T) {
	dir := t.TempDir()
	formerAuthority(t, dir)
	generate(t, dir, []string{"cp"}, []string{"node"})
	if name, err := handshake(t, filepath.Join(dir, "control-plane"), filepath.Join(dir, "node"), "cp"); err != nil || name != "node" {
		t.Errorf("got %q, %v", name, err)
	}
	c := must(pki.LoadControlPlane(filepath.Join(dir, "control-plane")))
	keys := filepath.Join(dir, "control-plane", pki.SigningFile)
	if err := write(filepath.Join(dir, "control-plane", pki.VerifyingFile), must(pki.LoadSigningKeys(keys)).Verifying().Encode()); err != nil {
		t.Fatal(err)
	}
	edge := member(t, c, filepath.Join(dir, "control-plane"), "edge", false)

	// A gateway of a former version asks for its next certificate with a key on P-256.
	request := must(x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))))
	if _, _, err := renewWith(c, must(edge.Certificate()), request); err != nil {
		t.Error(err)
	}

	r := rotation{file: keys, gateway: edge}
	if !accepts(edge, r.keys()) {
		t.Error("the gateway refuses the former key")
	}
	both := r.change(t, pki.RotateSigningKey)
	if curve(t, both[0].Public()) != elliptic.P384() {
		t.Error("the new key is not on P-384")
	}
	if changed, err := edge.Trust(both.Announce()); !changed || err != nil || !accepts(edge, both) {
		t.Errorf("the gateway does not move to the new key: %v, %v", changed, err)
	}
}

func TestSigningKeysOfOtherKinds(t *testing.T) {
	file := filepath.Join(t.TempDir(), "signing.key")
	weak := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	exchange := must(ecdh.X25519().GenerateKey(rand.Reader))
	for name, key := range map[string]crypto.PrivateKey{"P-256": weak, "X25519": exchange} {
		if err := write(file, private(key)); err != nil {
			t.Fatal(err)
		}
		if _, err := pki.LoadSigningKeys(file); err == nil {
			t.Errorf("a key of the kind %s is accepted", name)
		}
	}
	public := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: must(x509.MarshalPKIXPublicKey(&weak.PublicKey))})
	if _, err := pki.ParseVerifyingKeys(public); err == nil {
		t.Error("a public key on P-256 is accepted")
	}
	if (pki.VerifyingKeys{exchange.PublicKey()}).Verify([]byte("{}"), nil) {
		t.Error("a key that cannot sign checks a signature")
	}
}

func TestSecretOfTheSigningKey(t *testing.T) {
	r := newRotation(t)
	first, second := r.keys(), newRotation(t).keys()
	if first.Secret("a") != r.keys().Secret("a") || first.Secret("a") == first.Secret("b") || first.Secret("a") == second.Secret("a") {
		t.Error("the secret does not depend on the key and on its purpose only")
	}
}
