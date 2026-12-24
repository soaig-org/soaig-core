// Package marketplace makes, checks and installs the packages of plugins. Their format
// is described in https://github.com/soaig-org/soaig-marketplace.
package marketplace

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Format is the version of the catalog that this package reads.
const Format = "soaig-marketplace/v1"

// AnyPlatform is the platform of a plugin without compiled code.
const AnyPlatform = "any"

// Catalog lists the plugins of a marketplace.
type Catalog struct {
	Format  string   `json:"format"`
	Plugins []Plugin `json:"plugins"`
}

// Plugin is a plugin with its versions, the newest first.
type Plugin struct {
	Name       string    `json:"name"`
	Repository string    `json:"repository"`
	Versions   []Version `json:"versions"`
}

// Version is a published version of a plugin.
type Version struct {
	Version   string    `json:"version"`
	Soaig     string    `json:"soaig"`
	Withdrawn string    `json:"withdrawn"`
	Packages  []Package `json:"packages"`
}

// Package is an archive for one platform.
type Package struct {
	Platform  string `json:"platform"`
	URL       string `json:"url"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Signature []byte `json:"signature"`
}

// Release is a package with the plugin and the version that it holds.
type Release struct {
	Name, Version string
	Repository    string // of the source, empty when it is not known
	Package       Package
}

// ThirdPartyWarning goes with each plugin that ThirdParty tells apart. The format of the
// marketplace gives its text.
const ThirdPartyWarning = "This plugin comes from a third party. Soaig is not responsible for its code, " +
	"which sees all the traffic of the gateway. Install it only if you trust its author."

// ThirdParty tells whether the source is somewhere else than in the repositories of Soaig.
func (r *Release) ThirdParty() bool {
	return !strings.HasPrefix(r.Repository, "https://github.com/soaig-org/")
}

// ParseCatalog reads marketplace.json.
func ParseCatalog(content []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(content, &c); err != nil {
		return nil, fmt.Errorf("the catalog is not valid: %w", err)
	}
	if c.Format != Format {
		return nil, fmt.Errorf("the catalog has the format %q, and this version of Soaig reads %q", c.Format, Format)
	}
	return &c, nil
}

// Find returns the package to install. Without a version, it is the newest one that
// works with this version of Soaig.
func (c *Catalog) Find(name, version, soaig, platform string) (*Release, error) {
	i := slices.IndexFunc(c.Plugins, func(p Plugin) bool { return p.Name == name })
	if i < 0 {
		return nil, fmt.Errorf("the marketplace has no plugin %q", name)
	}
	reason := fmt.Errorf("the plugin %s has no version %s", name, version)
	if version == "" {
		reason = fmt.Errorf("no version of the plugin %s works with Soaig %s", name, soaig)
	}
	for _, v := range c.Plugins[i].Versions {
		if version != "" && v.Version != version {
			continue
		}
		found, err := v.find(name, soaig, platform)
		if err == nil {
			found.Repository = c.Plugins[i].Repository
			return found, nil
		}
		if version != "" {
			return nil, err
		}
	}
	return nil, reason
}

func (v Version) find(name, soaig, platform string) (*Release, error) {
	if v.Withdrawn != "" {
		return nil, fmt.Errorf("%s %s is withdrawn: %s", name, v.Version, v.Withdrawn)
	}
	if err := Supports(v.Soaig, soaig); err != nil {
		return nil, fmt.Errorf("%s %s: %w", name, v.Version, err)
	}
	for _, p := range v.Packages {
		if p.Platform == platform || p.Platform == AnyPlatform {
			return &Release{Name: name, Version: v.Version, Package: p}, nil
		}
	}
	return nil, fmt.Errorf("%s %s has no package for %s", name, v.Version, platform)
}
