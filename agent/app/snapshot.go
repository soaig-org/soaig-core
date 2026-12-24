package app

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

var errSignature = errors.New("the signature is not valid")

// isFinal tells that the same snapshot would fail again.
func isFinal(err error) bool {
	var refused *refusedError
	return errors.Is(err, errSignature) || errors.As(err, &refused)
}

// apply verifies a snapshot, installs its plugins, replaces the file of the gateway and asks for a
// reload. The previous file comes back when the gateway refuses the new one, so
// that a restart never loads a bad configuration.
func (a *agent) apply(ctx context.Context, s *syncpb.Snapshot) error {
	if !ed25519.Verify(a.key, s.GetBody(), s.GetSignature()) {
		return errSignature
	}
	needed := packagesOf(s.GetBody())
	if err := a.fetch(ctx, needed); err != nil {
		return err
	}
	// After a failure that may pass, the file is already the new one: what to put
	// back is what the first attempt replaced.
	if a.restore == nil {
		restore, err := restorer(a.Snapshot)
		if err != nil {
			return err
		}
		a.restore = restore
	}
	if err := writeAtomic(a.Snapshot, s.GetBody()); err != nil {
		return err
	}
	err := a.gateway.reload(ctx)
	if isFinal(err) {
		err = errors.Join(err, a.restore())
		a.restore = nil
	}
	if err != nil {
		return err
	}
	a.restore = nil
	if err := a.forget(needed); err != nil {
		a.logger.Warn("cannot remove the plugins that are not used any more", "error", err)
	}
	return a.instance.settle(filepath.Dir(a.Snapshot), a.Cluster)
}

// restorer returns what brings a file back to its present state.
func restorer(name string) (func() error, error) {
	previous, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return func() error { return os.Remove(name) }, nil
	}
	return func() error { return writeAtomic(name, previous) }, err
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
