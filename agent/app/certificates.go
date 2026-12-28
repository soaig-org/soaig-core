package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// certificatesFile is beside the snapshot. dataplane/soaig/certificates.lua reads it again
// every ten seconds: the gateway has nothing to be told.
const certificatesFile = "certificates.json"

// keep checks the public certificates and writes them for the gateway. Only its user can
// read the file, which holds private keys.
func (a *agent) keep(c *syncpb.Certificates) error {
	keys, err := a.identity.VerifyingKeys()
	if err != nil {
		return err
	}
	if !keys.VerifyCertificates(c.GetBody(), c.GetSignature()) {
		return fmt.Errorf("the certificates are refused: %w", pki.ErrSignature)
	}
	name := filepath.Join(filepath.Dir(a.Snapshot), certificatesFile)
	if present, err := os.ReadFile(name); err == nil && bytes.Equal(present, c.GetBody()) {
		return nil
	}
	if err := writeAtomic(name, c.GetBody()); err != nil {
		return fmt.Errorf("the certificates are not saved: %w", err)
	}
	a.logger.Info("certificates saved")
	return nil
}
