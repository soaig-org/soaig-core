package app

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// apply verifies a snapshot, replaces the file of the gateway and asks for a
// reload. The previous file comes back when the gateway refuses the new one, so
// that a restart never loads a bad configuration.
func (a *agent) apply(ctx context.Context, s *syncpb.Snapshot) error {
	if !ed25519.Verify(a.key, s.GetBody(), s.GetSignature()) {
		return errors.New("the signature is not valid")
	}
	previous, err := os.ReadFile(a.Snapshot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeAtomic(a.Snapshot, s.GetBody()); err != nil {
		return err
	}
	err = a.gateway.reload(ctx)
	var refused *refusedError
	if errors.As(err, &refused) {
		if previous == nil {
			return errors.Join(err, os.Remove(a.Snapshot))
		}
		return errors.Join(err, writeAtomic(a.Snapshot, previous))
	}
	if err != nil {
		return err
	}
	return a.instance.settle(filepath.Dir(a.Snapshot), a.Cluster)
}

// writeAtomic never leaves a partial file, even after a power loss.
func writeAtomic(name string, content []byte) error {
	file, err := os.CreateTemp(filepath.Dir(name), ".snapshot-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), name)
}
