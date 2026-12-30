package marketplace

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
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
	return parseManifest(content)
}

func parseManifest(content []byte) (*config.Manifest, error) {
	var manifest config.Manifest
	if err := yaml.Unmarshal(content, &manifest); err != nil {
		return nil, fmt.Errorf("plugin.yaml: %w", err)
	}
	return &manifest, nil
}

// Install checks an archive, then puts the plugin in its own folder of dir. It replaces
// the version that is there. On an error, that version stays.
func (r *Release) Install(content []byte, keys Keys, soaig, dir string) error {
	if err := r.Verify(content, keys); err != nil {
		return err
	}
	return r.install(content, soaig, dir)
}

// InstallUpload does the same for a plugin that nobody signed. Only its hash is checked:
// the caller must know where it comes from, and that the operator accepts it.
func (r *Release) InstallUpload(content []byte, soaig, dir string) error {
	if err := r.verifyHash(content); err != nil {
		return err
	}
	return r.install(content, soaig, dir)
}

func (r *Release) install(content []byte, soaig, dir string) error {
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
	return r.matches(manifest, soaig)
}

// Files checks an archive, and returns what the control plane needs of it.
func (r *Release) Files(content []byte, keys Keys, soaig string) (config.PluginFiles, error) {
	if err := r.Verify(content, keys); err != nil {
		return config.PluginFiles{}, err
	}
	files, manifest, err := r.read(content)
	if err != nil {
		return files, err
	}
	return files, r.matches(manifest, soaig)
}

func (r *Release) read(content []byte) (config.PluginFiles, *config.Manifest, error) {
	var files config.PluginFiles
	err := walkPlugin(content, r.Name, func(file string, _ *tar.Header, archive io.Reader) (err error) {
		switch file {
		case r.Name + "/plugin.yaml":
			files.Manifest, err = io.ReadAll(archive)
		case r.Name + "/schema.json":
			files.Schema, err = io.ReadAll(archive)
		case r.Name + "/" + config.LogoFile:
			files.Logo, err = io.ReadAll(archive)
		}
		return err
	})
	if err != nil {
		return files, nil, err
	}
	manifest, err := parseManifest(files.Manifest)
	if err != nil {
		return files, nil, err
	}
	return files, manifest, checkPresentation(manifest, files.Logo)
}

// File returns a file of the folder of the plugin, nil when the archive does not have it.
// It checks the archive first: what a database holds may have changed.
func (r *Release) File(content []byte, keys Keys, name string) ([]byte, error) {
	if err := r.Verify(content, keys); err != nil {
		return nil, err
	}
	var found []byte
	err := walkPlugin(content, r.Name, func(file string, _ *tar.Header, archive io.Reader) (err error) {
		if file == r.Name+"/"+name {
			found, err = io.ReadAll(archive)
		}
		return err
	})
	return found, err
}

func (r *Release) matches(manifest *config.Manifest, soaig string) error {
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
