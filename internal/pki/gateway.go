package pki

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Files of the renewed certificate, in the folder where a gateway keeps its state.
const (
	// renewedFile holds a certificate and its key: together, they are replaced at once.
	renewedFile          = "gateway.pem"
	renewedAuthorityFile = "gateway-ca.pem"
)

// Gateway is the identity of a gateway: the files that it was given, and the certificate
// that it renewed since.
type Gateway struct {
	// Dir is the folder that the administrator gave. It is only read.
	Dir string
	// State is where the renewed certificate is kept.
	State string
	// Write replaces a file at once, readable by its owner only.
	Write func(name string, content []byte) error
}

// identity is a certificate, and the authorities to trust with it.
type identity struct {
	certificate *tls.Certificate
	authorities []byte
}

// current returns the renewed certificate, unless the administrator gave another one since.
func (g Gateway) current() (identity, error) {
	authorities, err := os.ReadFile(filepath.Join(g.Dir, CAFile))
	if err != nil {
		return identity{}, err
	}
	given, err := reload(g.Dir)
	renewed, extended, missing := g.renewed()
	if missing == nil && (err != nil || bytes.Equal(given.Leaf.RawSubject, renewed.Leaf.RawSubject) && !given.Leaf.NotBefore.After(renewed.Leaf.NotBefore)) {
		return identity{certificate: renewed, authorities: slices.Concat(authorities, []byte("\n"), extended)}, nil
	}
	return identity{certificate: given, authorities: authorities}, err
}

func (g Gateway) renewed() (certificate *tls.Certificate, authority []byte, err error) {
	name := filepath.Join(g.State, renewedFile)
	pair, err := tls.LoadX509KeyPair(name, name)
	if err != nil {
		return nil, nil, err
	}
	authority, err = os.ReadFile(filepath.Join(g.State, renewedAuthorityFile))
	return &pair, authority, err
}

// Certificate is the one that the next handshake shows.
func (g Gateway) Certificate() (*x509.Certificate, error) {
	current, err := g.current()
	if err != nil {
		return nil, err
	}
	return current.certificate.Leaf, nil
}

// TLS presents the certificate, and only trusts its authority.
func (g Gateway) TLS() (*tls.Config, error) {
	current, err := g.current()
	if err != nil {
		return nil, err
	}
	pool, err := newPool(current.authorities)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", g.Dir, err)
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13, RootCAs: pool,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			latest, err := g.current()
			return latest.certificate, err
		},
	}, nil
}

// AnonymousTLS only trusts the authority of dir, and presents no certificate.
func AnonymousTLS(dir string) (*tls.Config, error) {
	content, err := os.ReadFile(filepath.Join(dir, CAFile))
	if err != nil {
		return nil, err
	}
	pool, err := newPool(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool}, nil
}

// Renew replaces the certificate when it is due. ask takes a certificate request to the
// control plane. The key is drawn here, and never leaves the gateway. It returns whether
// there is a new certificate, which the next connection shows.
func (g Gateway) Renew(ask func(request []byte) (cert, authority []byte, err error)) (bool, error) {
	current, err := g.current()
	if err != nil || !due(current.certificate.Leaf, time.Now()) {
		return false, err
	}
	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	cert, extended, err := ask(must(x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)))
	if err != nil {
		return false, err
	}
	if err := current.accepts(cert, extended, key); err != nil {
		return false, fmt.Errorf("the new certificate is refused: %w", err)
	}
	// The authority first: it also works with the previous certificate.
	return true, errors.Join(
		g.Write(filepath.Join(g.State, renewedAuthorityFile), extended),
		g.Write(filepath.Join(g.State, renewedFile), append(cert, encodePrivate(key)...)),
	)
}

// accepts checks a new certificate as the control plane will. An authority with another key
// is not the same one, whatever the control plane says.
func (i identity) accepts(cert, extended []byte, key *ecdsa.PrivateKey) error {
	pair, err := tls.X509KeyPair(cert, encodePrivate(key))
	if err != nil {
		return err
	}
	if !bytes.Equal(pair.Leaf.RawSubject, i.certificate.Leaf.RawSubject) {
		return errors.New("it has another name")
	}
	block, _ := pem.Decode(extended)
	if block == nil {
		return errors.New("it comes without its authority")
	}
	authority, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return err
	}
	known, err := parseCertificates(i.authorities)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(known, func(k *x509.Certificate) bool {
		return bytes.Equal(k.RawSubjectPublicKeyInfo, authority.RawSubjectPublicKeyInfo)
	}) {
		return errors.New("it comes from another authority")
	}
	pool := x509.NewCertPool()
	pool.AddCert(authority)
	_, err = pair.Leaf.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	return err
}
