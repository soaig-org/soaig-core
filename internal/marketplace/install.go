package marketplace

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"github.com/soaig-org/soaig-core/internal/config"
)

// ReadManifest reads the plugin.yaml of the folder of a plugin.
func ReadManifest(dir string) (*config.Manifest, error) {
	content, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		return nil, err
	}
	var manifest config.Manifest
	if err := yaml.Unmarshal(content, &manifest); err != nil {
		return nil, fmt.Errorf("plugin.yaml: %w", err)
	}
	return &manifest, nil
}

// Install checks an archive, then puts the plugin in its own folder of dir. It replaces
// the version that is there. On an error, that version stays.
func (r *Release) Install(content []byte, key ed25519.PublicKey, soaig, dir string) error {
	if err := r.Verify(content, key); err != nil {
		return err
	}
	if !config.ValidName(r.Name) {
		return fmt.Errorf("%q is not a valid name", r.Name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- the gateway may run as another user
		return err
	}
	// In the same folder, so that a rename is enough at the end. The name starts with a
	// point, which no plugin has.
	temporary, err := os.MkdirTemp(dir, ".install-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(temporary) }()
	if err := unpack(content, r.Name, temporary); err != nil {
		return err
	}
	unpacked := filepath.Join(temporary, r.Name)
	if err := r.check(unpacked, soaig); err != nil {
		return err
	}
	return replace(filepath.Join(dir, r.Name), unpacked, filepath.Join(temporary, "previous"))
}

// check compares the manifest of the package with what the catalog says.
func (r *Release) check(dir, soaig string) error {
	manifest, err := ReadManifest(dir)
	if err != nil {
		return err
	}
	if manifest.Name != r.Name || manifest.Version != r.Version {
		return fmt.Errorf("the package holds %s %s instead of %s %s", manifest.Name, manifest.Version, r.Name, r.Version)
	}
	return Supports(manifest.Soaig, soaig)
}

// replace moves a folder in the place of another one, which comes back on an error.
func replace(current, next, previous string) error {
	if err := os.Rename(current, previous); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(next, current); err != nil {
		return errors.Join(err, os.Rename(previous, current))
	}
	return nil
}
