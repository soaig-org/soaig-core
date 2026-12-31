package pki

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ControlPlaneName is in the certificate of a control plane that holds the key of its
// authority. A gateway that joined with a token checks this name, whatever the address is.
const ControlPlaneName = "soaig-control-plane"

const (
	// The prefix lets secret scanners recognize a leaked token.
	joinTokenPrefix = "soaig_join_"
	joinSecretBytes = 32
)

// ErrForeignAuthority tells that a token cannot designate the authority.
var ErrForeignAuthority = errors.New("join tokens need an authority that Soaig created")

var errNotAToken = errors.New("this is not a join token")

// CreateControlPlane writes the keys of a new control plane in dir, unless it holds some
// already. fresh is only asked then, and refuses an installation that lost its keys. It
// returns whether the keys are new.
func CreateControlPlane(dir string, fresh func() error) (bool, error) {
	names := []string{CAFile, authorityKeyFile, CertFile, KeyFile, SigningFile, VerifyingFile, EncryptionFile}
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	if err := fresh(); err != nil {
		return false, err
	}
	if err := createControlPlane(dir); err != nil {
		// Half of the keys would stop the next start.
		for _, name := range names {
			_ = os.Remove(filepath.Join(dir, name))
		}
		return false, err
	}
	return true, nil
}

func createControlPlane(dir string) error {
	if err := createAuthority(dir, time.Now()); err != nil {
		return err
	}
	ca, err := loadAuthority(dir)
	if err != nil {
		return err
	}
	return ca.issueControlPlane(dir, dir, nil, DefaultLifetime)
}

// JoinToken draws a token for a gateway that knows nothing of this control plane. It holds
// the public key of the authority, then a secret.
func (c *ControlPlane) JoinToken() (string, error) {
	if c.ca == nil {
		return "", ErrNoAuthority
	}
	if curveOf(must(c.ca.key.PublicKey.Bytes())) != c.ca.key.Curve || !bytes.Equal(c.ca.cert.RawSubject, authoritySubject()) {
		return "", ErrForeignAuthority
	}
	secret := make([]byte, joinSecretBytes)
	_, _ = rand.Read(secret) // never fails since Go 1.24
	content := append(must(c.ca.key.PublicKey.Bytes()), secret...)
	return joinTokenPrefix + base64.RawURLEncoding.EncodeToString(content), nil
}

// curveOf tells the curves of the authorities apart by the length of a point: P-384, or P-256
// for the ones that a version before 0.13.0 created.
func curveOf(point []byte) elliptic.Curve {
	for _, curve := range []elliptic.Curve{elliptic.P384(), elliptic.P256()} {
		if len(point) == 1+2*((curve.Params().BitSize+7)/8) {
			return curve
		}
	}
	return nil
}

func authoritySubject() []byte {
	return must(asn1.Marshal(authorityTemplate(time.Now()).Subject.ToRDNSequence()))
}

// authorityOfToken returns a certificate with the name and the key of the authority that a
// token designates. It is only a place to put this key, that TLS trusts: the signature is
// the one of a key that nobody keeps.
func authorityOfToken(token string) ([]byte, error) {
	encoded, prefixed := strings.CutPrefix(token, joinTokenPrefix)
	content, err := base64.RawURLEncoding.DecodeString(encoded)
	if !prefixed || err != nil || len(content) <= joinSecretBytes {
		return nil, errNotAToken
	}
	point := content[:len(content)-joinSecretBytes]
	curve := curveOf(point)
	if curve == nil {
		return nil, errNotAToken
	}
	public, err := ecdsa.ParseUncompressedPublicKey(curve, point)
	if err != nil {
		return nil, errNotAToken
	}
	template, unknown := authorityTemplate(time.Now()), newKey()
	return encode(certificateBlock, must(x509.CreateCertificate(rand.Reader, template, template, public, unknown))), nil
}

// Request is the certificate request (CSR) of a gateway, whose signature is checked.
type Request struct{ parsed *x509.CertificateRequest }

// ParseRequest reads a certificate request in DER.
func ParseRequest(der []byte) (Request, error) {
	parsed, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return Request{}, err
	}
	return Request{parsed}, parsed.CheckSignature()
}

// Key is a fingerprint of the key of the gateway.
func (r Request) Key() string {
	sum := sha256.Sum256(r.parsed.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

// Join signs the first certificate of a gateway, whose token was checked. All the gateways
// of a cluster have its name, and each one its own certificate. It lasts as long as the one
// of the control plane.
func (c *ControlPlane) Join(name string, cluster bool, request Request) (cert, authority []byte, err error) {
	if c.ca == nil {
		return nil, nil, ErrNoAuthority
	}
	own, err := c.current()
	if err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ca.extend(time.Now()); err != nil {
		return nil, nil, err
	}
	subject := pkix.Name{CommonName: name}
	if cluster {
		subject.OrganizationalUnit = []string{clusterUnit}
	}
	template := &x509.Certificate{
		Subject: subject, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cert, err = c.ca.sign(template, request.parsed.PublicKey, lifetimeOf(own.Leaf))
	return cert, c.ca.pem, err
}

// Membership is what a gateway receives when it joins, in PEM.
type Membership struct {
	Certificate, Authority []byte
	// VerifyingKeys check the snapshots.
	VerifyingKeys []byte
}

// Member tells whether the gateway has a certificate to show: the files that it was given,
// or the one of a control plane that it joined, until it ends.
func (g Gateway) Member() bool {
	if _, err := os.Lstat(filepath.Join(g.Dir, CAFile)); err == nil {
		return true
	}
	certificate, err := g.Certificate()
	return err == nil && time.Now().Before(certificate.NotAfter)
}

// Cluster is the one that the gateway joined with a token, if any.
func (g Gateway) Cluster() string {
	current, err := g.current()
	if err != nil || !current.joined || !IsCluster(current.certificate.Leaf) {
		return ""
	}
	return current.certificate.Leaf.Subject.CommonName
}

// VerifyingKeys reads the keys that check the snapshots: the ones that the control plane
// announced, unless the administrator gave another file since.
func (g Gateway) VerifyingKeys() (VerifyingKeys, error) {
	given, err := os.ReadFile(filepath.Join(g.Dir, VerifyingFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	replaced, missing := os.ReadFile(filepath.Join(g.State, replacedFile))
	if err != nil || missing == nil && bytes.Equal(given, replaced) {
		if announced, missing := LoadVerifyingKeys(filepath.Join(g.State, VerifyingFile)); missing == nil {
			return announced, nil
		}
	}
	return LoadVerifyingKeys(filepath.Join(g.Dir, VerifyingFile))
}

// Trust keeps the keys that the control plane announces, if one that the gateway trusts
// signed them. It returns whether they are new.
func (g Gateway) Trust(announced []byte, signatures [][]byte) (bool, error) {
	known, err := g.VerifyingKeys()
	if err != nil {
		return false, err
	}
	keys, err := ParseVerifyingKeys(announced)
	if err != nil || !known.verifyAnnounced(announced, signatures) {
		return false, ErrSignature
	}
	if keys.equal(known) {
		return false, nil
	}
	if err := g.Write(filepath.Join(g.State, VerifyingFile), announced); err != nil {
		return false, err
	}
	given, err := os.ReadFile(filepath.Join(g.Dir, VerifyingFile))
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return true, g.Write(filepath.Join(g.State, replacedFile), given)
}

// Joining is a gateway that has a token, and no certificate yet.
type Joining struct {
	gateway Gateway
	// key stays the same for each attempt: a token that works once accepts it again when
	// the answer was lost.
	key *ecdsa.PrivateKey
}

// Join prepares the first certificate.
func (g Gateway) Join() Joining {
	return Joining{gateway: g, key: newKey()}
}

// Request is the certificate request to send with the token.
func (j Joining) Request() []byte { return newRequest(j.key) }

// TLS only trusts the control plane that the token designates.
func (j Joining) TLS(token string) (*tls.Config, error) {
	authority, err := authorityOfToken(token)
	if err != nil {
		return nil, err
	}
	pool, err := newPool(authority)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool, ServerName: ControlPlaneName}, nil
}

// Accept checks and keeps what the control plane answered to a token.
func (j Joining) Accept(token string, m Membership) error {
	authority, err := authorityOfToken(token)
	if err != nil {
		return err
	}
	if _, err := verify(m.Certificate, m.Authority, authority, j.key); err != nil {
		return fmt.Errorf("the certificate is refused: %w", err)
	}
	if _, err := ParseVerifyingKeys(m.VerifyingKeys); err != nil {
		return fmt.Errorf("the keys of the snapshots are refused: %w", err)
	}
	if err := j.gateway.Write(filepath.Join(j.gateway.State, VerifyingFile), m.VerifyingKeys); err != nil {
		return err
	}
	return j.gateway.keep(m.Certificate, m.Authority, j.key)
}
