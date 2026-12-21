// Package pki issues the certificates and signing keys of the synchronization
// channel, and verifies snapshots.
package pki

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Files written by Generate, and read by the control plane and the agent.
const (
	CAFile        = "ca.crt"
	CertFile      = "tls.crt"
	KeyFile       = "tls.key"
	SigningFile   = "signing.key"
	VerifyingFile = "signing.pub"
)

// authorityDir holds the keys that issue everything else. Keep it offline.
const authorityDir = "authority"

const (
	authorityKeyFile  = "ca.key"
	authorityValidity = 10 * 365 * 24 * time.Hour
	validity          = 365 * 24 * time.Hour
)

type authority struct {
	cert      *x509.Certificate
	key       *ecdsa.PrivateKey
	pem       []byte
	signing   []byte
	verifying []byte
}

func createAuthority(dir string, now time.Time) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	template := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "Soaig CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(authorityValidity),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	signing, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return err
	}
	verifying, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		return err
	}
	return writeAll(dir, map[string][]byte{
		CAFile: encode("CERTIFICATE", der), authorityKeyFile: encode("PRIVATE KEY", keyDER),
		SigningFile: encode("PRIVATE KEY", signing), VerifyingFile: encode("PUBLIC KEY", verifying),
	})
}

func loadAuthority(dir string) (*authority, error) {
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, CAFile), filepath.Join(dir, authorityKeyFile))
	if err != nil {
		return nil, err
	}
	key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("the authority key is not an ECDSA key")
	}
	a := &authority{cert: pair.Leaf, key: key, pem: encode("CERTIFICATE", pair.Certificate[0])}
	if a.signing, err = os.ReadFile(filepath.Join(dir, SigningFile)); err != nil {
		return nil, err
	}
	a.verifying, err = os.ReadFile(filepath.Join(dir, VerifyingFile))
	return a, err
}

func (a *authority) issue(name string, usage x509.ExtKeyUsage, hosts []string, now time.Time) (cert, key []byte, err error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	template := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(validity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
	}
	for _, host := range hosts {
		if ip := net.ParseIP(host); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, host)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &private.PublicKey, a.key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(private)
	return encode("CERTIFICATE", der), encode("PRIVATE KEY", keyDER), err
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	return n
}

func encode(kind string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
}

// Generate writes one folder for the control plane, reachable under hosts, and
// one for each data plane. The first run creates the authority; later runs reuse
// it, to add a node or renew certificates. It is meant for development and small
// installations: use your own PKI otherwise.
func Generate(dir string, hosts, dataPlanes []string) error {
	now := time.Now()
	authorityPath := filepath.Join(dir, authorityDir)
	// Only a missing folder is created. Replacing a damaged authority would cut
	// off every existing node.
	if _, err := os.Stat(authorityPath); errors.Is(err, os.ErrNotExist) {
		if err := createAuthority(authorityPath, now); err != nil {
			return fmt.Errorf("creating the authority: %w", err)
		}
	}
	ca, err := loadAuthority(authorityPath)
	if err != nil {
		return fmt.Errorf("loading the authority: %w", err)
	}

	if len(hosts) > 0 {
		cert, key, err := ca.issue("soaig-control-plane", x509.ExtKeyUsageServerAuth, hosts, now)
		if err != nil {
			return err
		}
		if err := writeAll(filepath.Join(dir, "control-plane"), map[string][]byte{
			CAFile: ca.pem, CertFile: cert, KeyFile: key, SigningFile: ca.signing,
		}); err != nil {
			return err
		}
	}
	for _, name := range dataPlanes {
		cert, key, err := ca.issue(name, x509.ExtKeyUsageClientAuth, nil, now)
		if err != nil {
			return err
		}
		if err := writeAll(filepath.Join(dir, name), map[string][]byte{
			CAFile: ca.pem, CertFile: cert, KeyFile: key, VerifyingFile: ca.verifying,
		}); err != nil {
			return err
		}
	}
	return nil
}

func writeAll(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	for name, content := range files {
		mode := os.FileMode(0o644)
		if name == KeyFile || name == SigningFile || name == authorityKeyFile {
			mode = 0o600
		}
		if err := os.WriteFile(filepath.Join(dir, name), content, mode); err != nil {
			return err
		}
	}
	return nil
}

func readPEM(file string) ([]byte, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(content)
	if block == nil {
		return nil, fmt.Errorf("%s: no PEM block", file)
	}
	return block.Bytes, nil
}

// LoadSigningKey reads the Ed25519 key that signs snapshots.
func LoadSigningKey(file string) (ed25519.PrivateKey, error) {
	der, err := readPEM(file)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	private, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: not an Ed25519 key", file)
	}
	return private, nil
}

// LoadVerifyingKey reads the public key that checks snapshots.
func LoadVerifyingKey(file string) (ed25519.PublicKey, error) {
	der, err := readPEM(file)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	public, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%s: not an Ed25519 key", file)
	}
	return public, nil
}

func loadPool(dir string) (*x509.CertPool, error) {
	content, err := os.ReadFile(filepath.Join(dir, CAFile))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(content) {
		return nil, errors.New("no certificate in " + filepath.Join(dir, CAFile))
	}
	return pool, nil
}

// reload reads the certificate at every handshake, so that a renewed one is used
// without a restart.
func reload(dir string) (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile))
	return &cert, err
}

// ServerTLS requires a client certificate signed by the authority of dir.
func ServerTLS(dir string) (*tls.Config, error) {
	pool, err := loadPool(dir)
	if err != nil {
		return nil, err
	}
	if _, err := reload(dir); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		ClientAuth:     tls.RequireAndVerifyClientCert,
		ClientCAs:      pool,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return reload(dir) },
	}, nil
}

// ClientTLS presents the certificate of dir, and only trusts its authority.
func ClientTLS(dir string) (*tls.Config, error) {
	pool, err := loadPool(dir)
	if err != nil {
		return nil, err
	}
	if _, err := reload(dir); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:           tls.VersionTLS13,
		RootCAs:              pool,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return reload(dir) },
	}, nil
}
