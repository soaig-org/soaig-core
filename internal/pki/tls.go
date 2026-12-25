package pki

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"time"
)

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

// Expiry reads when the certificate of dir expires.
func Expiry(dir string) (time.Time, error) {
	cert, err := reload(dir)
	if err != nil {
		return time.Time{}, err
	}
	return cert.Leaf.NotAfter, nil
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

// AnonymousTLS only trusts the authority of dir, and presents no certificate.
func AnonymousTLS(dir string) (*tls.Config, error) {
	pool, err := loadPool(dir)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool}, nil
}

// ClientTLS presents the certificate of dir, and only trusts its authority.
func ClientTLS(dir string) (*tls.Config, error) {
	config, err := AnonymousTLS(dir)
	if err != nil {
		return nil, err
	}
	if _, err := reload(dir); err != nil {
		return nil, err
	}
	config.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return reload(dir) }
	return config, nil
}
