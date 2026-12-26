package pki

import (
	"bytes"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// RevokedFile lists the certificates that the control plane refuses, in the
// standard format (CRL). Any authority can write one.
const RevokedFile = "crl.pem"

// issuedFile keeps every certificate given to a gateway: a renewed one stays
// valid until it expires, and must be revoked with the others.
const issuedFile = "issued.pem"

const (
	certificateBlock = "CERTIFICATE"
	revokedBlock     = "X509 CRL"
)

// Revoke refuses, from now on, every certificate issued to these data planes and
// clusters. It writes the list beside the authority and in the folder of the
// control plane.
func Revoke(dir string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	ca, err := loadAuthority(filepath.Join(dir, AuthorityDir))
	if err != nil {
		return fmt.Errorf("loading the authority: %w", err)
	}
	list := &x509.RevocationList{Number: new(big.Int)}
	if ca.revoked != nil {
		if list, err = parseRevoked(ca.revoked, []*x509.Certificate{ca.cert}); err != nil {
			return err
		}
	}
	now := time.Now()
	for _, name := range names {
		certificates, err := ca.issuedTo(dir, name)
		if err != nil {
			return err
		}
		for _, certificate := range certificates {
			if !lists(list, certificate.SerialNumber) {
				list.RevokedCertificateEntries = append(list.RevokedCertificateEntries,
					x509.RevocationListEntry{SerialNumber: certificate.SerialNumber, RevocationTime: now})
			}
		}
	}
	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:                    new(big.Int).Add(list.Number, big.NewInt(1)),
		ThisUpdate:                now,
		NextUpdate:                ca.cert.NotAfter,
		RevokedCertificateEntries: list.RevokedCertificateEntries,
	}, ca.cert, ca.key)
	if err != nil {
		return fmt.Errorf("signing the list of the revoked certificates: %w", err)
	}
	files := map[string][]byte{RevokedFile: encode(revokedBlock, der)}
	return errors.Join(writeAll(filepath.Join(dir, AuthorityDir), files), writeAll(filepath.Join(dir, controlPlaneDir), files))
}

// issuedTo returns the certificates of one name. The one in its folder may be
// older than issuedFile.
func (a *authority) issuedTo(dir, name string) ([]*x509.Certificate, error) {
	var found []*x509.Certificate
	for _, file := range []string{filepath.Join(dir, AuthorityDir, issuedFile), filepath.Join(dir, name, CertFile)} {
		content, err := os.ReadFile(file)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		certificates, err := parseCertificates(content)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		for _, certificate := range certificates {
			if certificate.Subject.CommonName == name && bytes.Equal(certificate.RawIssuer, a.cert.RawSubject) {
				found = append(found, certificate)
			}
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("no certificate was issued to %q", name)
	}
	return found, nil
}

func (a *authority) remember(certificate []byte) error {
	file, err := os.OpenFile(filepath.Join(a.dir, issuedFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(certificate)
	return errors.Join(err, file.Close())
}

func parseCertificates(content []byte) ([]*x509.Certificate, error) {
	var der []byte
	for block, rest := pem.Decode(content); block != nil; block, rest = pem.Decode(rest) {
		if block.Type == certificateBlock {
			der = append(der, block.Bytes...)
		}
	}
	return x509.ParseCertificates(der)
}

// parseRevoked reads a list, which one of the authorities must have signed.
func parseRevoked(content []byte, authorities []*x509.Certificate) (*x509.RevocationList, error) {
	block, _ := pem.Decode(content)
	if block == nil || block.Type != revokedBlock {
		return nil, fmt.Errorf("%s: no list of revoked certificates in PEM", RevokedFile)
	}
	list, err := x509.ParseRevocationList(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", RevokedFile, err)
	}
	signed := func(authority *x509.Certificate) bool { return list.CheckSignatureFrom(authority) == nil }
	if !slices.ContainsFunc(authorities, signed) {
		return nil, fmt.Errorf("%s: not signed by an authority of %s", RevokedFile, CAFile)
	}
	return list, nil
}

func lists(list *x509.RevocationList, serial *big.Int) bool {
	return slices.ContainsFunc(list.RevokedCertificateEntries, func(entry x509.RevocationListEntry) bool {
		return entry.SerialNumber.Cmp(serial) == 0
	})
}

// Revocations is the list that a control plane follows.
type Revocations struct {
	dir string

	mu   sync.Mutex
	list *x509.RevocationList // nil without file
	// lines are the ones that an administrator removed, by Line.
	lines map[string]bool
}

// Refuse replaces the lines of certificates that an administrator removed.
func (r *Revocations) Refuse(lines []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = make(map[string]bool, len(lines))
	for _, line := range lines {
		r.lines[line] = true
	}
}

// LoadRevocations reads the list of dir. Without file, nothing is revoked.
func LoadRevocations(dir string) (*Revocations, error) {
	r := &Revocations{dir: dir}
	return r, r.Reload()
}

// Reload reads the list again. The previous one stays when the file is damaged or
// gone: a mistake must not let a stolen gateway come back.
func (r *Revocations) Reload() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	content, err := os.ReadFile(filepath.Join(r.dir, RevokedFile))
	if errors.Is(err, os.ErrNotExist) && r.list == nil {
		return nil
	}
	if err != nil {
		return err
	}
	trusted, err := os.ReadFile(filepath.Join(r.dir, CAFile))
	if err != nil {
		return err
	}
	authorities, err := parseCertificates(trusted)
	if err != nil {
		return err
	}
	list, err := parseRevoked(content, authorities)
	if err != nil {
		return err
	}
	r.list = list
	return nil
}

// Revoked tells whether the lists hold a certificate, or the one that it renews.
func (r *Revocations) Revoked(certificate *x509.Certificate) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lines[Line(certificate)] || r.list != nil && bytes.Equal(r.list.RawIssuer, certificate.RawIssuer) &&
		(lists(r.list, certificate.SerialNumber) || lists(r.list, origin(certificate)))
}
