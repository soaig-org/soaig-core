package certificates

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"slices"
	"time"
)

const (
	issuerLifetime = 10 * 365 * 24 * time.Hour
	serialBits     = 120
	// The clock of a gateway may be a little late.
	clockSkew  = time.Minute
	minRSABits = 2048
	// To check the signature of a larger key takes seconds.
	maxRSABits = 8192
	// RFC 5280, appendix A.1. A host may be longer.
	maxCommonName = 64
)

// requestBlocks are the names of a certificate request in PEM. Windows writes the second one.
var requestBlocks = []string{"CERTIFICATE REQUEST", "NEW CERTIFICATE REQUEST"}

// Errors of a certificate request. Their text completes the name of the field.
var (
	ErrNoRequest = errors.New("must be a certificate request (CSR) in PEM, signed by its own key")
	ErrWeakKey   = errors.New("must have an ECDSA or Ed25519 key, or an RSA key of 2048 to 8192 bits")
)

// Issuer signs the certificates of the clients of one workspace, or of its servers.
type Issuer struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

// Issued is a certificate that an issuer signed.
type Issued struct {
	// PEM is the certificate alone: the gateways know its authority.
	PEM string
	// Serial is in hexadecimal, as openssl shows it.
	Serial              string
	NotBefore, NotAfter time.Time
}

// Revoked is a certificate that the gateways must refuse.
type Revoked struct {
	Serial string
	At     time.Time
}

// must is for the operations on keys and templates that this package makes, which only fail
// when the program is wrong.
func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func newKey() *ecdsa.PrivateKey { return must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)) }

func newSerial() *big.Int {
	return must(rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), serialBits)))
}

func encodePEM(kind string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

func encodeKey(key *ecdsa.PrivateKey) string {
	return encodePEM(keyBlock, must(x509.MarshalPKCS8PrivateKey(key)))
}

// NewIssuer creates an authority that signs clients or servers, whichever usage says, and no
// other authority.
func NewIssuer(name string, usage x509.ExtKeyUsage, now time.Time) *Issuer {
	key := newKey()
	template := &x509.Certificate{
		SerialNumber: newSerial(), Subject: pkix.Name{CommonName: name},
		NotBefore: now.Add(-clockSkew), NotAfter: now.Add(issuerLifetime),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	der := must(x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key))
	return &Issuer{certificate: must(x509.ParseCertificate(der)), key: key}
}

// LoadIssuer reads what Certificate and Key returned.
func LoadIssuer(certificate, key string) (*Issuer, error) {
	pair, err := tls.X509KeyPair([]byte(certificate), []byte(key))
	if err != nil {
		return nil, fmt.Errorf("reading an authority: %w", err)
	}
	private, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("reading an authority: its key is not an ECDSA key")
	}
	return &Issuer{certificate: pair.Leaf, key: private}, nil
}

// Certificate returns the public part, in PEM.
func (i *Issuer) Certificate() string { return encodePEM(certificateBlock, i.certificate.Raw) }

// Key returns the private key, in PEM.
func (i *Issuer) Key() string { return encodeKey(i.key) }

// NotAfter is when the authority expires.
func (i *Issuer) NotAfter() time.Time { return i.certificate.NotAfter }

// NewKeyPair draws the key of a client or of a server, and returns it in PEM too.
func NewKeyPair() (public any, private string) {
	key := newKey()
	return &key.PublicKey, encodeKey(key)
}

// ParseRequest returns the public key of a certificate request. The rest of the request does
// not count: whoever signs decides the name and the usages.
func ParseRequest(content string) (any, error) {
	block, _ := pem.Decode([]byte(content))
	if block == nil || !slices.Contains(requestBlocks, block.Type) {
		return nil, ErrNoRequest
	}
	request, err := ReadRequest(block.Bytes)
	if err != nil {
		return nil, err
	}
	return request.PublicKey, nil
}

// ReadRequest reads a certificate request in DER, whose key is strong enough to be signed.
func ReadRequest(der []byte) (*x509.CertificateRequest, error) {
	request, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return nil, ErrNoRequest
	}
	if !IsStrong(request.PublicKey) {
		return nil, ErrWeakKey
	}
	if request.CheckSignature() != nil {
		return nil, ErrNoRequest
	}
	return request, nil
}

// IsStrong tells whether a public key may be signed. Call it before anything else is done with
// a key that comes from someone else: the time to check a signature grows with the key.
func IsStrong(public any) bool {
	switch key := public.(type) {
	case ed25519.PublicKey:
		return true
	case *ecdsa.PublicKey:
		return key.Curve != elliptic.P224()
	case *rsa.PublicKey:
		return key.N.BitLen() >= minRSABits && key.N.BitLen() <= maxRSABits
	default:
		return false
	}
}

// Issue signs the certificate of a client, or of the server that has this name. It never
// outlives the authority.
func (i *Issuer) Issue(name string, public any, lifetime time.Duration, now time.Time) Issued {
	template := &x509.Certificate{
		SerialNumber: newSerial(), Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-clockSkew), NotAfter: now.Add(lifetime),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: i.certificate.ExtKeyUsage,
		BasicConstraintsValid: true,
	}
	if slices.Contains(template.ExtKeyUsage, x509.ExtKeyUsageServerAuth) {
		nameServer(template, name)
	}
	if template.NotAfter.After(i.certificate.NotAfter) {
		template.NotAfter = i.certificate.NotAfter
	}
	der := must(x509.CreateCertificate(rand.Reader, template, i.certificate, public, i.key))
	signed := must(x509.ParseCertificate(der))
	return Issued{
		PEM: encodePEM(certificateBlock, der), Serial: signed.SerialNumber.Text(16), NotBefore: signed.NotBefore, NotAfter: signed.NotAfter,
	}
}

// nameServer writes the name where whoever calls the server looks for it.
func nameServer(template *x509.Certificate, name string) {
	if address := net.ParseIP(name); address != nil {
		template.IPAddresses = []net.IP{address}
	} else {
		template.DNSNames = []string{name}
	}
	if len(name) > maxCommonName {
		template.Subject = pkix.Name{}
	}
}

// Revoke returns the list of the revoked certificates, in PEM. The number grows with each
// list. A list lasts as long as the authority: the next one replaces it.
func (i *Issuer) Revoke(revoked []Revoked, number int64, now time.Time) (string, error) {
	list := &x509.RevocationList{Number: big.NewInt(number), ThisUpdate: now.Add(-clockSkew), NextUpdate: i.certificate.NotAfter}
	for _, r := range revoked {
		serial, ok := new(big.Int).SetString(r.Serial, 16)
		if !ok {
			return "", fmt.Errorf("revoking a certificate: %q is not a serial number", r.Serial)
		}
		list.RevokedCertificateEntries = append(list.RevokedCertificateEntries, x509.RevocationListEntry{SerialNumber: serial, RevocationTime: r.At})
	}
	return encodePEM(revocationsBlock, must(x509.CreateRevocationList(rand.Reader, list, i.certificate, i.key))), nil
}
