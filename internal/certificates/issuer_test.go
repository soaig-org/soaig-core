package certificates_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/testcert"
)

func leaf(t *testing.T, content string) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode([]byte(content))
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestIssue(t *testing.T) {
	now := time.Now()
	issuer, err := certificates.LoadIssuer(roundTrip(certificates.NewIssuer("Clients of shop", x509.ExtKeyUsageClientAuth, now)))
	if err != nil {
		t.Fatal(err)
	}
	if normalized, err := certificates.ParseAuthorities(issuer.Certificate()); err != nil || normalized != issuer.Certificate() {
		t.Errorf("a workspace would not accept the authority as it is: %v", err)
	}
	public, private := certificates.NewKeyPair()
	issued := issuer.Issue("partner", public, 24*time.Hour, now)
	if _, err := tls.X509KeyPair([]byte(issued.PEM), []byte(private)); err != nil {
		t.Error(err)
	}
	certificate, roots := leaf(t, issued.PEM), x509.NewCertPool()
	roots.AddCert(leaf(t, issuer.Certificate()))
	if _, err := certificate.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Error(err)
	}
	if _, err := certificate.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err == nil {
		t.Error("the certificate of a client works for a server")
	}
	if certificate.Subject.CommonName != "partner" || certificate.IsCA || certificate.SerialNumber.Text(16) != issued.Serial || !certificate.NotAfter.Equal(issued.NotAfter) {
		t.Errorf("got %+v", issued)
	}
	if long := issuer.Issue("partner", public, 20*365*24*time.Hour, now); !long.NotAfter.Equal(issuer.NotAfter()) {
		t.Errorf("a certificate outlives its authority: %s", long.NotAfter)
	}
}

func TestIssueForServers(t *testing.T) {
	now := time.Now()
	issuer := certificates.NewIssuer("Servers of shop", x509.ExtKeyUsageServerAuth, now)
	roots := x509.NewCertPool()
	roots.AddCert(leaf(t, issuer.Certificate()))
	public, _ := certificates.NewKeyPair()
	for _, host := range []string{"orders.internal", "192.0.2.7", "2001:db8::7", strings.Repeat("a", 60) + ".internal"} {
		signed := leaf(t, issuer.Issue(host, public, time.Hour, now).PEM)
		if _, err := signed.Verify(x509.VerifyOptions{Roots: roots, DNSName: host}); err != nil {
			t.Errorf("%s: %v", host, err)
		}
		if _, err := signed.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
			t.Errorf("the certificate of the server %s works for a client", host)
		}
		if len(signed.Subject.CommonName) > 64 {
			t.Errorf("%s: a name over the limit of RFC 5280", host)
		}
	}
}

func roundTrip(i *certificates.Issuer) (certificate, key string) { return i.Certificate(), i.Key() }

func TestLoadIssuerRefuses(t *testing.T) {
	if _, err := certificates.LoadIssuer("nothing", "nothing"); err == nil {
		t.Error("no error without a certificate")
	}
	_, private, _ := ed25519.GenerateKey(rand.Reader)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: tomorrow}
	der, err := x509.CreateCertificate(rand.Reader, template, template, private.Public(), private)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := x509.MarshalPKCS8PrivateKey(private)
	if _, err := certificates.LoadIssuer(encode("CERTIFICATE", der), encode("PRIVATE KEY", key)); err == nil {
		t.Error("no error with a key that the control plane never makes")
	}
}

func encode(kind string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

func TestRevoke(t *testing.T) {
	now := time.Now()
	issuer := certificates.NewIssuer("Clients of shop", x509.ExtKeyUsageClientAuth, now)
	list, err := issuer.Revoke([]certificates.Revoked{{Serial: "4f1c0a", At: now}}, 7, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := certificates.ParseRevocations(list, issuer.Certificate()); err != nil {
		t.Errorf("a gateway would not accept the list: %v", err)
	}
	block, _ := pem.Decode([]byte(list))
	parsed, err := x509.ParseRevocationList(block.Bytes)
	if err != nil || parsed.Number.Int64() != 7 || len(parsed.RevokedCertificateEntries) != 1 || parsed.RevokedCertificateEntries[0].SerialNumber.Text(16) != "4f1c0a" {
		t.Errorf("got %+v, %v", parsed, err)
	}
	if _, err := issuer.Revoke([]certificates.Revoked{{Serial: "not hexadecimal"}}, 8, now); err == nil {
		t.Error("no error for a wrong serial number")
	}
}

// hugeRequest has a key that takes minutes to create, and a wrong signature.
func hugeRequest(t *testing.T) []byte {
	t.Helper()
	modulus := new(big.Int).SetBit(big.NewInt(1), 1<<14, 1)
	key, err := x509.MarshalPKIXPublicKey(&rsa.PublicKey{N: modulus, E: 65537})
	if err != nil {
		t.Fatal(err)
	}
	type content struct {
		Version    int
		Subject    pkix.RDNSequence
		Key        asn1.RawValue
		Attributes []asn1.RawValue `asn1:"tag:0"`
	}
	request, err := asn1.Marshal(struct {
		Content   content
		Algorithm pkix.AlgorithmIdentifier
		Signature asn1.BitString
	}{
		content{Key: asn1.RawValue{FullBytes: key}},
		pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 11}, Parameters: asn1.NullRawValue},
		asn1.BitString{Bytes: []byte{1}, BitLength: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestParseRequest(t *testing.T) {
	request := func(kind string, key crypto.Signer) string {
		der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "root"}}, key)
		if err != nil {
			t.Fatal(err)
		}
		return encode(kind, der)
	}
	strong, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	small, _ := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	long, _ := rsa.GenerateKey(rand.Reader, 2048)
	short, _ := rsa.GenerateKey(rand.Reader, 1024)
	_, edwards, _ := ed25519.GenerateKey(rand.Reader)
	forged, _ := pem.Decode([]byte(request("CERTIFICATE REQUEST", strong)))
	forged.Bytes[len(forged.Bytes)-1] ^= 1
	certificate, _ := testcert.New(t, tomorrow, "a.test")

	for name, c := range map[string]struct {
		content string
		want    error
	}{
		"ECDSA":              {request("CERTIFICATE REQUEST", strong), nil},
		"RSA":                {request("CERTIFICATE REQUEST", long), nil},
		"Ed25519":            {request("CERTIFICATE REQUEST", edwards), nil},
		"from Windows":       {request("NEW CERTIFICATE REQUEST", strong), nil},
		"short RSA":          {request("CERTIFICATE REQUEST", short), certificates.ErrWeakKey},
		"huge RSA":           {encode("CERTIFICATE REQUEST", hugeRequest(t)), certificates.ErrWeakKey},
		"small curve":        {request("CERTIFICATE REQUEST", small), certificates.ErrWeakKey},
		"nothing":            {"", certificates.ErrNoRequest},
		"not a request":      {certificate, certificates.ErrNoRequest},
		"signed by nobody":   {string(pem.EncodeToMemory(forged)), certificates.ErrNoRequest},
		"nothing in the PEM": {encode("CERTIFICATE REQUEST", nil), certificates.ErrNoRequest},
	} {
		public, err := certificates.ParseRequest(c.content)
		if !errors.Is(err, c.want) || (err == nil) != (public != nil) {
			t.Errorf("%s: got %v, %v", name, public, err)
		}
	}
}
