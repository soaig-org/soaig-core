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
// An uploaded one may change without a new version. No name has an "@", so that it never
// takes the folder of a plugin whose signature was checked.
func (a *agent) folder(name string, p config.SnapshotPackage) string {
	folder := name + "-" + p.Version
	if p.Uploaded != "" {
		folder += "@" + p.Uploaded
	}
	return filepath.Join(a.pluginsDir(), folder)
}

func (a *agent) pluginsDir() string { return filepath.Join(filepath.Dir(a.Snapshot), "plugins") }

// fetch downloads the plugins that are not on the disk yet. The control plane is not
// trusted for them: only a key of the marketplace makes a package valid. An operator may
// accept the uploaded ones too, which only the signature of the snapshot covers. Without
// this, they stay out and the gateway refuses the snapshot.
func (a *agent) fetch(ctx context.Context, wanted packages) error {
	for name, p := range wanted {
		if p.Uploaded != "" && !a.AcceptsUploads {
			continue
		}
		if err := a.fetchOne(ctx, name, p); err != nil {
			return fmt.Errorf("plugin %s %s: %w", name, p.Version, err)
		}
	}
	return nil
}

func (a *agent) fetchOne(ctx context.Context, name string, p config.SnapshotPackage) error {
	if !config.ValidName(name) || !config.ValidName(p.Version) || p.Uploaded != "" && !config.ValidName(p.Uploaded) {
		return errors.New("its name, its version or its hash is not valid")
	}
	release, err := releaseFor(name, p)
	if err != nil {
		return err
	}
	folder := a.folder(name, p)
	// The hash is written last, once the plugin is complete.
	mark := filepath.Join(folder, "sha256")
	if present, err := os.ReadFile(mark); err == nil && string(present) == release.Package.SHA256 {
		return nil
	}
	answer, err := a.client.GetPackage(ctx, &syncpb.PackageRequest{Plugin: name, Sha256: release.Package.SHA256})
	if err != nil {
		return err
	}
	destination := filepath.Join(folder, "plugins")
	if p.Uploaded != "" {
		err = release.InstallUpload(answer.GetContent(), internal.Version, destination)
	} else {
		release.Package.Signature = answer.GetSignature()
		err = release.Install(answer.GetContent(), a.MarketplaceKeys, internal.Version, destination)
	}
	if err != nil {
		return err
	}
	a.logger.Info("plugin installed", "plugin", name, "version", p.Version, "uploaded", p.Uploaded != "")
	return writeAtomic(mark, []byte(release.Package.SHA256))
}

// releaseFor chooses the package for this machine.
func releaseFor(name string, p config.SnapshotPackage) (*marketplace.Release, error) {
	if p.Uploaded != "" {
		return &marketplace.Release{
			Name: name, Version: p.Version, Package: marketplace.Package{Platform: marketplace.AnyPlatform, SHA256: p.Uploaded},
		}, nil
	}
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
		keep[a.folder(name, p)] = true
	}
	for _, entry := range entries {
		if folder := filepath.Join(a.pluginsDir(), entry.Name()); !keep[folder] {
			err = errors.Join(err, os.RemoveAll(folder))
		}
	}
	return err
}
