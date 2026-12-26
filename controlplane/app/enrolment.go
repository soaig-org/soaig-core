package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/pki"
)

const (
	localTokenLifetime = time.Hour
	// A gateway always finds a token that works for a while.
	localTokenPeriod = localTokenLifetime / 2
	// The database may be away for a moment.
	localTokenRetry = 5 * time.Second
)

// createKeys prepares the folder of a new installation.
func createKeys(ctx context.Context, c Config, logger *slog.Logger) error {
	created, err := pki.CreateControlPlane(c.TLSDir, func() error { return store.CheckUnused(ctx, c.DatabaseURL) })
	if errors.Is(err, store.ErrUsedDatabase) {
		return fmt.Errorf("%s holds no key: %w. Restore your copy of this folder", c.TLSDir, err)
	}
	if err != nil {
		return fmt.Errorf("creating the keys of the control plane: %w", err)
	}
	if created {
		logger.Warn("the keys of this installation are new: keep a copy of this folder", "folder", c.TLSDir)
	}
	return nil
}

// localTokens writes the file that the gateways of the same machine read.
type localTokens struct {
	Config
	authority *pki.ControlPlane
	store     *store.Store
	logger    *slog.Logger
}

// write replaces the file before its token ends, until ctx ends.
func (l localTokens) write(ctx context.Context) {
	for {
		next := localTokenPeriod
		if err := l.replace(ctx); err != nil && ctx.Err() == nil {
			l.logger.Error("cannot write SOAIG_JOIN_TOKEN_FILE", "error", err)
			next = localTokenRetry
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (l localTokens) replace(ctx context.Context) error {
	token, err := l.authority.JoinToken()
	if err != nil {
		return err
	}
	if err := l.store.CreateLocalJoinToken(ctx, apikey.Hash(token), time.Now().Add(localTokenLifetime)); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(l.JoinTokenFile), ".join-token-")
	if err != nil {
		return err
	}
	_, err = file.WriteString(token + "\n")
	return errors.Join(err, file.Close(), os.Rename(file.Name(), l.JoinTokenFile))
}
