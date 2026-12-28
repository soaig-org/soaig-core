// Package pki issues the certificates and signing keys of the synchronization
// channel, and verifies snapshots.
package pki

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Files written by Generate, and read by the control plane and the agent.
const (
	CAFile        = "ca.crt"
	CertFile      = "tls.crt"
	KeyFile       = "tls.key"
	SigningFile   = "signing.key"
	VerifyingFile = "signing.pub"
	// replacedFile is the copy of a signing.pub that the announced keys replace, see Gateway.Trust.
	replacedFile = "signing-replaced.pub"
	// EncryptionFile protects the private keys that the database holds, see internal/keyring.
	EncryptionFile = "encryption.key"
)

// AuthorityDir holds the keys that issue everything else. Keep a copy of it.
const AuthorityDir = "authority"

const controlPlaneDir = "control-plane"

// Generate writes one folder for the control plane, reachable under hosts, and
// one for each data plane. The first run creates the authority; later runs reuse
// it, to add a node or renew certificates. It is meant for development and small
// installations: use your own PKI otherwise.
func Generate(dir string, hosts, dataPlanes []string, lifetime time.Duration) error {
	if err := refuseReserved(dataPlanes); err != nil {
		return err
	}
	authorityPath := filepath.Join(dir, AuthorityDir)
	// Only a missing folder is created. Replacing a damaged authority would cut
	// off every existing node.
	if _, err := os.Stat(authorityPath); errors.Is(err, os.ErrNotExist) {
		if err := createAuthority(authorityPath, time.Now()); err != nil {
			return fmt.Errorf("creating the authority: %w", err)
		}
	}
	ca, err := loadAuthority(authorityPath)
	if err != nil {
		return fmt.Errorf("loading the authority: %w", err)
	}
	if err := ca.extend(time.Now()); err != nil {
		return fmt.Errorf("extending the authority: %w", err)
	}
	if err := writeAll(authorityPath, map[string][]byte{CAFile: ca.pem, VerifyingFile: ca.verifying}); err != nil {
		return err
	}

	if len(hosts) > 0 {
		if err := ca.issueControlPlane(filepath.Join(dir, controlPlaneDir), authorityPath, hosts, lifetime); err != nil {
			return err
		}
	}
	for _, name := range dataPlanes {
		if err := ca.issueClient(filepath.Join(dir, name), pkix.Name{CommonName: name}, lifetime); err != nil {
			return err
		}
	}
	return nil
}

// issueControlPlane writes the folder of the control plane. It holds the key of the
// authority, to renew the certificates. authorityPath keeps the key that encrypts its
// database.
func (a *authority) issueControlPlane(dir, authorityPath string, hosts []string, lifetime time.Duration) error {
	encryption, err := encryptionKey(authorityPath)
	if err != nil {
		return err
	}
	cert, key, err := a.issue(pkix.Name{CommonName: ControlPlaneName}, x509.ExtKeyUsageServerAuth,
		append(slices.Clone(hosts), ControlPlaneName), lifetime)
	if err != nil {
		return err
	}
	files := map[string][]byte{
		CAFile: a.pem, authorityKeyFile: encodePrivate(a.key), CertFile: cert, KeyFile: key,
		SigningFile: a.signing, EncryptionFile: encryption,
	}
	if a.revoked != nil {
		files[RevokedFile] = a.revoked
	}
	return writeAll(dir, files)
}

// refuseReserved keeps the folders that are not the ones of a gateway: its certificate
// would replace the one of the control plane.
func refuseReserved(names []string) error {
	for _, name := range names {
		if name == AuthorityDir || name == controlPlaneDir {
			return fmt.Errorf("%q is the name of another folder: choose another one", name)
		}
	}
	return nil
}

// clusterUnit is the organizational unit of the certificates that belong to a
// cluster. All its gateways share one.
const clusterUnit = "cluster"

// GenerateClusters writes one folder for each cluster, beside the ones of
// Generate, which must have created the authority.
func GenerateClusters(dir string, clusters []string, lifetime time.Duration) error {
	if err := refuseReserved(clusters); err != nil {
		return err
	}
	ca, err := loadAuthority(filepath.Join(dir, AuthorityDir))
	if err != nil {
		return fmt.Errorf("loading the authority: %w", err)
	}
	for _, name := range clusters {
		subject := pkix.Name{CommonName: name, OrganizationalUnit: []string{clusterUnit}}
		if err := ca.issueClient(filepath.Join(dir, name), subject, lifetime); err != nil {
			return err
		}
	}
	return nil
}

// IsCluster tells whether a certificate belongs to a cluster, and not to a
// single gateway.
func IsCluster(certificate *x509.Certificate) bool {
	return slices.Contains(certificate.Subject.OrganizationalUnit, clusterUnit)
}

func (a *authority) issueClient(dir string, subject pkix.Name, lifetime time.Duration) error {
	cert, key, err := a.issue(subject, x509.ExtKeyUsageClientAuth, nil, lifetime)
	if err != nil {
		return err
	}
	if err := a.remember(cert); err != nil {
		return err
	}
	return writeAll(dir, map[string][]byte{CAFile: a.pem, CertFile: cert, KeyFile: key, VerifyingFile: a.verifying})
}

// writeAll creates a folder. Only its owner can read the private keys.
func writeAll(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	for name, content := range files {
		mode := os.FileMode(0o644)
		if slices.Contains([]string{KeyFile, SigningFile, EncryptionFile, authorityKeyFile}, name) {
			mode = 0o600
		}
		if err := os.WriteFile(filepath.Join(dir, name), content, mode); err != nil {
			return err
		}
	}
	return nil
}
