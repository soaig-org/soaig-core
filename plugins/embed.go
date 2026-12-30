// Package plugins embeds the manifests, configuration schemas and logos of the
// official plugins. Their Lua code only runs in the data plane.
package plugins

import (
	"embed"
	"io/fs"
	"os"
)

//go:embed */plugin.yaml */schema.json */logo.svg
var official embed.FS

// Folders returns the official plugins, and the ones of dir unless it is empty.
func Folders(dir string) []fs.FS {
	if dir == "" {
		return []fs.FS{official}
	}
	return []fs.FS{official, os.DirFS(dir)}
}
