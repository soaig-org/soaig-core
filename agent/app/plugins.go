package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// packages are the plugins that a snapshot needs and that are not in the image. Each
// version has its own folder, so that the previous snapshot can come back.
type packages map[string]config.SnapshotPackage

// packagesOf reads the list in a snapshot. The gateway judges the rest of the document.
func packagesOf(body []byte) packages {
	var document struct {
		InstalledPlugins packages `json:"installed_plugins"`
	}
	_ = json.Unmarshal(body, &document)
	return document.InstalledPlugins
}

// folder is where dataplane/soaig/plugins.lua looks for a version of a plugin.
func (a *agent) folder(name, version string) string {
	return filepath.Join(a.pluginsDir(), name+"-"+version)
}

func (a *agent) pluginsDir() string { return filepath.Join(filepath.Dir(a.Snapshot), "plugins") }

// fetch downloads the plugins that are not on the disk yet. The control plane is not
// trusted for them: only a key of the marketplace makes a package valid.
func (a *agent) fetch(ctx context.Context, wanted packages) error {
	for name, p := range wanted {
		if err := a.fetchOne(ctx, name, p); err != nil {
			return fmt.Errorf("plugin %s %s: %w", name, p.Version, err)
		}
	}
	return nil
}

func (a *agent) fetchOne(ctx context.Context, name string, p config.SnapshotPackage) error {
	if !config.ValidName(name) || !config.ValidName(p.Version) {
		return errors.New("its name or its version is not valid")
	}
	release, err := releaseFor(name, p)
	if err != nil {
		return err
	}
	folder := a.folder(name, p.Version)
	// The hash is written last, once the plugin is complete.
	mark := filepath.Join(folder, "sha256")
	if present, err := os.ReadFile(mark); err == nil && string(present) == release.Package.SHA256 {
		return nil
	}
	answer, err := a.client.GetPackage(ctx, &syncpb.PackageRequest{Plugin: name, Sha256: release.Package.SHA256})
	if err != nil {
		return err
	}
	release.Package.Signature = answer.GetSignature()
	if err := release.Install(answer.GetContent(), a.MarketplaceKeys, internal.Version, filepath.Join(folder, "plugins")); err != nil {
		return err
	}
	a.logger.Info("plugin installed", "plugin", name, "version", p.Version)
	return writeAtomic(mark, []byte(release.Package.SHA256))
}

// releaseFor chooses the package for this machine.
func releaseFor(name string, p config.SnapshotPackage) (*marketplace.Release, error) {
	for _, platform := range []string{runtime.GOOS + "/" + runtime.GOARCH, marketplace.AnyPlatform} {
		if sum, found := p.SHA256[platform]; found {
			return &marketplace.Release{
				Name: name, Version: p.Version, Package: marketplace.Package{Platform: platform, SHA256: sum},
			}, nil
		}
	}
	return nil, errors.New("it has no package for this platform")
}

// forget removes the versions that the running snapshot does not need any more.
func (a *agent) forget(needed packages) error {
	entries, err := os.ReadDir(a.pluginsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for name, p := range needed {
		keep[a.folder(name, p.Version)] = true
	}
	for _, entry := range entries {
		if folder := filepath.Join(a.pluginsDir(), entry.Name()); !keep[folder] {
			err = errors.Join(err, os.RemoveAll(folder))
		}
	}
	return err
}
