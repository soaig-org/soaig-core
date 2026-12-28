package app

import (
	"fmt"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// trust checks and keeps the keys that sign what the control plane sends.
func (a *agent) trust(k *syncpb.SigningKeys) error {
	changed, err := a.identity.Trust(k.GetKeys(), k.GetSignatures())
	if err != nil {
		return fmt.Errorf("the signing keys of the control plane are not saved: %w", err)
	}
	if changed {
		a.logger.Info("the control plane changed its signing keys")
	}
	return nil
}
