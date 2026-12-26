package pki

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"path/filepath"
)

func newPool(authorities []byte) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(authorities) {
		return nil, errors.New("no certificate in " + CAFile)
	}
	return pool, nil
}

// reload reads the certificate at every handshake, so that a renewed one is used
// without a restart.
func reload(dir string) (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile))
	return &cert, err
}
