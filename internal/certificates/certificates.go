// Package certificates reads the public certificates of the workspaces, and tells which
// hosts each one serves.
package certificates

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	certificateBlock = "CERTIFICATE"
	keyBlock         = "PRIVATE KEY"
)

// Errors of a certificate or a key that a gateway could not use. Their text completes a
// sentence that begins with the name of the field.
var (
	ErrNoCertificate = errors.New("must be a certificate in PEM, followed by the ones of its authority")
	ErrNoHost        = errors.New("names no host: an old certificate, or one that is not for a site")
	ErrExpired       = errors.New("has expired")
	ErrNoKey         = errors.New("must be a private key in PEM, without a password")
	ErrMismatch      = errors.New("is not the one of this certificate")
	ErrNotForClient  = errors.New("is not for a client: ask its authority for one with the usage clientAuth")
	ErrNoAuthority   = errors.New("must be the certificates of authorities, in PEM")
)

// Certificate is a public certificate, with the ones of its authority after it.
type Certificate struct {
	// Chain is in PEM.
	Chain string
	leaf  *x509.Certificate
}

// Parse reads a certificate and its chain. What is around the PEM blocks is left out.
func Parse(content string) (*Certificate, error) {
	chain, all := decode(content)
	if len(all) == 0 {
		return nil, ErrNoCertificate
	}
	return &Certificate{Chain: chain, leaf: all[0]}, nil
}

// decode reads certificates in PEM, and writes them again without what is around them. It
// returns none when anything else is there.
func decode(content string) (string, []*x509.Certificate) {
	var text strings.Builder
	var all []*x509.Certificate
	rest := []byte(content)
	for {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			return text.String(), all
		}
		if block.Type != certificateBlock {
			return "", nil
		}
		parsed, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return "", nil
		}
		all = append(all, parsed)
		text.Write(pem.EncodeToMemory(&pem.Block{Type: certificateBlock, Bytes: block.Bytes}))
	}
}

// ParseAuthorities reads the authorities that sign the certificates of the other side, up to
// their roots: the gateway trusts nothing below. A certificate that signs itself is its own
// authority. It returns them in PEM, without what is around them.
func ParseAuthorities(content string) (string, error) {
	text, all := decode(content)
	if len(all) == 0 {
		return "", ErrNoAuthority
	}
	known := map[string]bool{}
	for _, c := range all {
		known[string(c.RawSubject)] = true
	}
	for _, c := range all {
		if !c.IsCA && !bytes.Equal(c.RawSubject, c.RawIssuer) {
			return "", ErrNoAuthority
		}
		if !known[string(c.RawIssuer)] {
			return "", fmt.Errorf("must go up to the root: %q is missing", c.Issuer.CommonName)
		}
	}
	return text, nil
}

// Check refuses a certificate that no client would accept now.
func (c *Certificate) Check(now time.Time) error {
	if len(c.leaf.DNSNames) == 0 {
		return ErrNoHost
	}
	if now.After(c.leaf.NotAfter) {
		return ErrExpired
	}
	return nil
}

// CheckClient refuses a certificate that no server would accept now from a client.
func (c *Certificate) CheckClient(now time.Time) error {
	usages := c.leaf.ExtKeyUsage
	if len(usages)+len(c.leaf.UnknownExtKeyUsage) > 0 && !slices.Contains(usages, x509.ExtKeyUsageClientAuth) && !slices.Contains(usages, x509.ExtKeyUsageAny) {
		return ErrNotForClient
	}
	if now.After(c.leaf.NotAfter) {
		return ErrExpired
	}
	return nil
}

// ParseKey reads the private key of the certificate. It returns it in PEM, in the only
// format that is kept.
func (c *Certificate) ParseKey(content string) ([]byte, error) {
	pair, err := tls.X509KeyPair([]byte(c.Chain), []byte(content))
	if err != nil {
		if strings.Contains(err.Error(), "does not match") {
			return nil, ErrMismatch
		}
		return nil, ErrNoKey // the reason could hold a part of the key
	}
	der, _ := x509.MarshalPKCS8PrivateKey(pair.PrivateKey) // it knows every key that was just read
	return pem.EncodeToMemory(&pem.Block{Type: keyBlock, Bytes: der}), nil
}

// Description is what everyone may know of a certificate.
type Description struct {
	// Names are the ones in the certificate, whatever its workspace serves.
	Names       []string  `json:"names"`
	Issuer      string    `json:"issuer"`
	Fingerprint string    `json:"fingerprint"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
}

// Describe returns what everyone may know of the certificate.
func (c *Certificate) Describe() Description {
	issuer := c.leaf.Issuer.CommonName
	if organizations := c.leaf.Issuer.Organization; len(organizations) > 0 {
		issuer = strings.TrimSpace(organizations[0] + " " + issuer)
	}
	sum := sha256.Sum256(c.leaf.Raw)
	return Description{
		Names: c.names(), Issuer: issuer, Fingerprint: hex.EncodeToString(sum[:]),
		NotBefore: c.leaf.NotBefore, NotAfter: c.leaf.NotAfter,
	}
}

func (c *Certificate) names() []string {
	names := make([]string, len(c.leaf.DNSNames))
	for i, name := range c.leaf.DNSNames {
		names[i] = strings.ToLower(name)
	}
	return names
}

// Serves returns the names that the certificate covers among the hosts of a workspace. A
// workspace never takes the host of another one with a certificate that names it.
func (c *Certificate) Serves(hosts []string) []string {
	served := []string{}
	for _, name := range c.names() {
		for _, host := range hosts {
			switch {
			case includes(host, name):
				served = append(served, name)
			case covers(name, host):
				served = append(served, host)
			}
		}
	}
	slices.Sort(served)
	return slices.Compact(served)
}

// includes tells whether the host of a workspace includes a name. Its wildcard stands for
// any number of labels, as in the router of the gateway.
func includes(host, name string) bool {
	parent, wildcard := strings.CutPrefix(host, "*")
	return host == name || wildcard && strings.HasSuffix(strings.TrimPrefix(name, "*"), parent)
}

// covers tells whether a name of a certificate is good for a host. Its wildcard stands for
// one label.
func covers(name, host string) bool {
	parent, wildcard := strings.CutPrefix(name, "*.")
	_, rest, _ := strings.Cut(host, ".")
	return wildcard && rest == parent
}
