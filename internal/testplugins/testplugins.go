// Package testplugins stands in for the plugins of the marketplace, for the tests of what
// the control plane does with the ones that name services, have paths or have a price. The
// real ones are in soaig-marketplace, which tests them on this repository.
package testplugins

import (
	"embed"
	"io/fs"

	"github.com/soaig-org/soaig-core/plugins"
)

//go:embed */plugin.yaml */schema.json
var standIns embed.FS

// Folders returns the plugins of the image and the stand-ins.
func Folders() []fs.FS { return append(plugins.Folders(""), standIns) }
