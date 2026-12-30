// Package testcert issues public certificates for the tests.
package testcert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// Authority signs certificates that are not for a host.
type Authority struct {
	PEM         string
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

// NewAuthority returns an authority that signs itself, or that parent signs.
func NewAuthority(t testing.TB, name string, parent *Authority) *Authority {
	t.Helper()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	a := &Authority{key: newKey(t)}
	a.PEM, a.certificate = sign(t, template, parent, a.key)
	return a
}

// Issue returns a certificate for these usages, valid until the given time, and its key.
func (a *Authority) Issue(t testing.TB, until time.Time, name string, usages ...x509.ExtKeyUsage) (certificate, key string) {
	t.Helper()
	private := newKey(t)
	certificate, _ = sign(t, &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: until.AddDate(0, -3, 0), NotAfter: until, ExtKeyUsage: usages,
	}, a, private)
	return certificate, encodeKey(t, private)
}

// Revoke returns the revocation list of the authority, with these certificates.
func (a *Authority) Revoke(t testing.TB, revoked ...string) string {
	t.Helper()
	list := &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: time.Now().Add(-time.Hour), NextUpdate: time.Now().Add(time.Hour)}
	for _, certificate := range revoked {
		block, _ := pem.Decode([]byte(certificate))
		parsed, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		list.RevokedCertificateEntries = append(list.RevokedCertificateEntries, x509.RevocationListEntry{SerialNumber: parsed.SerialNumber, RevocationTime: list.ThisUpdate})
	}
	der, err := x509.CreateRevocationList(rand.Reader, list, a.certificate, a.key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: der}))
}

func newKey(t testing.TB) *ecdsa.PrivateKey {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return private
}

func encodeKey(t testing.TB, private *ecdsa.PrivateKey) string {
	t.Helper()
	secret, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: secret}))
}

// sign returns what the authority signs, or the key itself without one.
func sign(t testing.TB, template *x509.Certificate, authority *Authority, key *ecdsa.PrivateKey) (string, *x509.Certificate) {
	t.Helper()
	issuer, signer := template, key
	if authority != nil {
		issuer, signer = authority.certificate, authority.key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, issuer, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), parsed
}

// New returns a certificate that signs itself, valid until the given time, and its key.
func New(t testing.TB, until time.Time, names ...string) (certificate, key string) {
	t.Helper()
	private := newKey(t)
	certificate, _ = sign(t, &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), DNSNames: names,
		Subject:   pkix.Name{Organization: []string{"Test"}, CommonName: "CA"},
		NotBefore: until.AddDate(0, -3, 0), NotAfter: until,
	}, nil, private)
	return certificate, encodeKey(t, private)
}
