package pki

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// ErrNoAuthority tells that the control plane does not hold the key of the authority.
var ErrNoAuthority = errors.New("the control plane has no ca.key")

// originScheme begins the address that a renewed certificate holds: the serial number of
// the first of its line, which the list of revoked certificates names.
const originScheme = "soaig-origin"

// due tells that it is time for the next certificate. The half that is left gives time to a
// gateway that is stopped, and to a failure.
func due(certificate *x509.Certificate, now time.Time) bool {
	return now.After(certificate.NotBefore.Add(certificate.NotAfter.Sub(certificate.NotBefore) / 2))
}

// ControlPlane holds the certificate that the gateways check and, with the key of the
// authority, renews it and theirs.
type ControlPlane struct {
	dir string

	mu sync.Mutex
	// ca is nil without the key of the authority.
	ca *authority
	// renewed replaces the certificate of dir once it is due. It stays in memory: each
	// instance of the control plane has its own.
	renewed *tls.Certificate
}

// LoadControlPlane reads the folder of a control plane.
func LoadControlPlane(dir string) (*ControlPlane, error) {
	c := &ControlPlane{dir: dir}
	_, err := os.Stat(filepath.Join(dir, authorityKeyFile))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if c.ca, err = loadIssuer(dir); err != nil {
		return nil, fmt.Errorf("loading the authority: %w", err)
	}
	return c, nil
}

// TLS checks the client certificates, and requires one unless a gateway may join: it has
// none yet. The synchronization server then checks who may do what.
func (c *ControlPlane) TLS() (*tls.Config, error) {
	content, err := os.ReadFile(filepath.Join(c.dir, CAFile))
	if err != nil {
		return nil, err
	}
	if c.ca != nil {
		if err := c.ca.extend(time.Now()); err != nil {
			return nil, err
		}
		content = append(content, c.ca.pem...)
	}
	pool, err := newPool(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.dir, err)
	}
	if _, err := c.current(); err != nil {
		return nil, err
	}
	policy := tls.RequireAndVerifyClientCert
	if c.ca != nil {
		policy = tls.VerifyClientCertIfGiven
	}
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		ClientAuth:     policy,
		ClientCAs:      pool,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return c.current() },
	}, nil
}

// ServerTLS shows the same certificate, to clients that identify themselves in another way.
func (c *ControlPlane) ServerTLS() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return c.current() },
	}
}

// Certificate is the one that the next handshake shows.
func (c *ControlPlane) Certificate() (*x509.Certificate, error) {
	current, err := c.current()
	if err != nil {
		return nil, err
	}
	return current.Leaf, nil
}

func (c *ControlPlane) current() (*tls.Certificate, error) {
	given, err := reload(c.dir)
	now := time.Now()
	// The certificates of the first versions of Soaig do not have the name that a gateway
	// checks when it joined.
	if err != nil || c.ca == nil || !due(given.Leaf, now) && slices.Contains(given.Leaf.DNSNames, ControlPlaneName) {
		return given, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ca.issued(given.Leaf) {
		return given, nil
	}
	if c.renewed != nil && !due(c.renewed.Leaf, now) {
		return c.renewed, nil
	}
	if err := c.ca.extend(now); err != nil {
		return nil, err
	}
	cert, key, err := c.ca.issueAgain(given.Leaf)
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, err
	}
	c.renewed = &pair
	return c.renewed, nil
}

// Renew signs the next certificate of a gateway, whose current one was verified. request is
// a certificate request: only its key counts, the name stays the one that the connection
// proved. It also returns the authority, which may last longer than the one that
// the gateway knows.
func (c *ControlPlane) Renew(current *x509.Certificate, request Request) (cert, authority []byte, err error) {
	if c.ca == nil {
		return nil, nil, ErrNoAuthority
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ca.issued(current) {
		return nil, nil, errors.New("another authority signed the certificate of this gateway")
	}
	if err := c.ca.extend(time.Now()); err != nil {
		return nil, nil, err
	}
	template := next(current)
	template.URIs = []*url.URL{{Scheme: originScheme, Opaque: Line(current)}}
	cert, err = c.ca.sign(template, request.parsed.PublicKey, lifetimeOf(current))
	return cert, c.ca.pem, err
}

// next describes the certificate that follows another one, with the same name and use.
func next(current *x509.Certificate) *x509.Certificate {
	return &x509.Certificate{
		RawSubject: current.RawSubject, DNSNames: current.DNSNames, IPAddresses: current.IPAddresses,
		KeyUsage: current.KeyUsage, ExtKeyUsage: current.ExtKeyUsage,
	}
}

// Line names the certificates that a gateway renewed from the same first one.
func Line(certificate *x509.Certificate) string { return origin(certificate).Text(16) }

func lifetimeOf(certificate *x509.Certificate) time.Duration {
	return certificate.NotAfter.Sub(certificate.NotBefore) - clockSkew
}

// origin is the serial number of the first certificate of a line. Whoever revokes a gateway
// only knows that one.
func origin(certificate *x509.Certificate) *big.Int {
	for _, uri := range certificate.URIs {
		if serial, ok := new(big.Int).SetString(uri.Opaque, 16); ok && uri.Scheme == originScheme {
			return serial
		}
	}
	return certificate.SerialNumber
}
