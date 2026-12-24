package marketplace

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Limits of a package once it is unpacked.
const (
	maxFiles = 10_000
	maxSize  = 256 << 20
)

// Pack makes the archive of a plugin from its folder. The same files always give the
// same archive. The tests of the plugin, in spec, stay out.
func Pack(dir, name string) ([]byte, error) {
	var buffer bytes.Buffer
	compressed, _ := gzip.NewWriterLevel(&buffer, gzip.BestCompression) // the level is valid
	archive := tar.NewWriter(compressed)
	err := filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if relative == "spec" {
				return fs.SkipDir
			}
			return nil
		}
		return add(archive, file, path.Join(name, filepath.ToSlash(relative)))
	})
	if err := errors.Join(err, archive.Close(), compressed.Close()); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func add(archive *tar.Writer, file, name string) error {
	info, err := os.Lstat(file)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", file)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	header := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(content)), Mode: int64(permissions(info.Mode()))}
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	_, err = archive.Write(content)
	return err
}

// permissions keeps one thing of a mode: whether the file is a program.
func permissions(mode fs.FileMode) fs.FileMode {
	if mode&0o100 != 0 {
		return 0o755
	}
	return 0o644
}

// unpack writes the files of an archive in a folder that exists. All of them must be in
// a folder with the name of the plugin.
func unpack(content []byte, name, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return walkPlugin(content, name, func(file string, header *tar.Header, archive io.Reader) error {
		if header.Typeflag == tar.TypeDir {
			return root.MkdirAll(file, 0o755)
		}
		return write(root, archive, file, permissions(header.FileInfo().Mode()))
	})
}

// requiredFiles are the ones without which a gateway cannot run a plugin.
var requiredFiles = []string{"plugin.yaml", "schema.json", "handler.lua"}

// walkPlugin calls visit for each file and folder of the package of a plugin, and refuses
// what cannot be installed. The control plane and the agent both use it: what the first
// one accepts, the second one can unpack.
func walkPlugin(content []byte, name string, visit func(file string, header *tar.Header, archive io.Reader) error) error {
	seen := places{}
	err := walk(content, func(header *tar.Header, archive io.Reader) error {
		file := path.Clean(header.Name)
		if !filepath.IsLocal(file) || file != name && !strings.HasPrefix(file, name+"/") {
			return fmt.Errorf("the package has a file out of the folder %s: %q", name, header.Name)
		}
		if header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeReg {
			return fmt.Errorf("the package has something else than files and folders: %q", header.Name)
		}
		if !seen.add(file, header.Typeflag == tar.TypeDir) {
			return fmt.Errorf("the package has two files in the same place: %q", header.Name)
		}
		return visit(file, header, archive)
	})
	if err != nil {
		return err
	}
	for _, required := range requiredFiles {
		if isFolder, found := seen[path.Join(name, required)]; !found || isFolder {
			return fmt.Errorf("the package has no %s", required)
		}
	}
	return nil
}

// places are the paths of an archive, and whether each one is a folder.
type places map[string]bool

// add returns false when the path, or a folder above it, is already a file.
func (p places) add(file string, isFolder bool) bool {
	if wasFolder, found := p[file]; found {
		return isFolder && wasFolder
	}
	if parent := path.Dir(file); parent != "." && !p.add(parent, true) {
		return false
	}
	p[file] = isFolder
	return true
}

// walk calls visit for each entry of an archive, within the limits.
func walk(content []byte, visit func(*tar.Header, io.Reader) error) error {
	compressed, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		return fmt.Errorf("the package cannot be read: %w", err)
	}
	limited := &io.LimitedReader{R: compressed, N: maxSize}
	archive := tar.NewReader(limited)
	for range maxFiles {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("the package cannot be read, or is larger than %d MiB: %w", maxSize>>20, err)
		}
		if err := visit(header, archive); err != nil {
			return err
		}
	}
	return fmt.Errorf("the package has more than %d files", maxFiles)
}

func write(root *os.Root, content io.Reader, file string, mode fs.FileMode) error {
	if err := root.MkdirAll(path.Dir(file), 0o755); err != nil {
		return err
	}
	output, err := root.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(output, content)
	return errors.Join(err, output.Close())
}
