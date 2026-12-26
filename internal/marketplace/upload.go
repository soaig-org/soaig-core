package marketplace

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/soaig-org/soaig-core/internal/config"
)

// ReadUpload reads the archive of a plugin that an administrator sends. No catalog tells
// what it holds: its folder gives its name, and its manifest its version.
func ReadUpload(content []byte, soaig string) (*Release, config.PluginFiles, error) {
	name, err := uploadedName(content)
	if err != nil {
		return nil, config.PluginFiles{}, err
	}
	release := &Release{Name: name, Package: Package{Platform: AnyPlatform, SHA256: digest(content)}}
	files, manifest, err := release.read(content)
	if err != nil {
		return nil, files, err
	}
	if !semver.IsValid("v"+manifest.Version) || !config.ValidName(manifest.Version) {
		return nil, files, fmt.Errorf("plugin.yaml: %q is not a version, such as 0.1.0", manifest.Version)
	}
	release.Version = manifest.Version
	return release, files, release.matches(manifest, soaig)
}

// uploadedName returns the name of the folder that holds everything.
func uploadedName(content []byte) (string, error) {
	name := ""
	err := walk(content, func(header *tar.Header, _ io.Reader) error {
		file := path.Clean(header.Name)
		if file == "." { // tar writes it for "tar -C folder ."
			return nil
		}
		folder, rest, _ := strings.Cut(file, "/")
		if rest == "" && header.Typeflag != tar.TypeDir {
			return noFolder(file)
		}
		if name == "" {
			name = folder
		}
		// The same file must run on each gateway, whatever its processor.
		if rest == "engine" {
			return errors.New("a plugin that brings a program cannot be sent as a file")
		}
		return nil
	})
	if err == nil && !config.ValidName(name) {
		err = noFolder(name)
	}
	return name, err
}

func noFolder(found string) error {
	return fmt.Errorf("the package must hold one folder, with the name of the plugin, and has %q", found)
}
