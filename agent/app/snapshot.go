package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// isFinal tells that the same snapshot would fail again.
func isFinal(err error) bool {
	var refused *refusedError
	return errors.Is(err, pki.ErrSignature) || errors.As(err, &refused)
}

// candidateSuffix follows the name of the snapshot. dataplane/soaig/config.lua knows it too.
const candidateSuffix = ".next"

// apply verifies a snapshot, installs its plugins, writes it beside the file of the
// gateway and asks for a reload. The gateway replaces its file itself, once it knows
// that the new one is good: whenever it restarts, it finds a configuration that works.
func (a *agent) apply(ctx context.Context, s *syncpb.Snapshot) error {
	keys, err := a.identity.VerifyingKeys()
	if err != nil {
		return err
	}
	if !keys.Verify(s.GetBody(), s.GetSignature()) {
		return pki.ErrSignature
	}
	needed := packagesOf(s.GetBody())
	if err := a.fetch(ctx, needed); err != nil {
		return err
	}
	candidate := a.Snapshot + candidateSuffix
	if err := writeAtomic(candidate, s.GetBody()); err != nil {
		return err
	}
	if err := a.gateway.reload(ctx); err != nil {
		if isFinal(err) {
			err = errors.Join(err, os.Remove(candidate))
		}
		return err
	}
	if err := a.forget(needed); err != nil {
		a.logger.Warn("cannot remove the plugins that are not used any more", "error", err)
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
