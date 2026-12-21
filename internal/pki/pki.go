// Package pki issues the certificates and signing keys of the synchronization
// channel, and verifies snapshots.
package pki

import (
	"crypto/x509"
	"errors"
	"fmt"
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
		files := map[string][]byte{CAFile: ca.pem, CertFile: cert, KeyFile: key, SigningFile: ca.signing}
		if err := writeAll(filepath.Join(dir, "control-plane"), files); err != nil {
			return err
		}
	}
	for _, name := range dataPlanes {
		cert, key, err := ca.issue(name, x509.ExtKeyUsageClientAuth, nil, now)
		if err != nil {
			return err
		}
		files := map[string][]byte{CAFile: ca.pem, CertFile: cert, KeyFile: key, VerifyingFile: ca.verifying}
		if err := writeAll(filepath.Join(dir, name), files); err != nil {
			return err
		}
	}
	return nil
}

// writeAll creates a folder. Only its owner can read the private keys.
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
