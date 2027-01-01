// Package marketplace makes, checks and installs the packages of plugins. Their format
// is described in https://github.com/soaig-org/soaig-marketplace.
package marketplace

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Format is the version of the catalog that this package reads.
const Format = "soaig-marketplace/v1"

// AnyPlatform is the platform of a plugin without compiled code.
const AnyPlatform = "any"

// Platforms are those of the image of the gateway. The control plane does not know which
// ones its gateways have: a plugin that it installs works on each of them.
var Platforms = []string{"linux/amd64", "linux/arm64"}

// Catalog lists the plugins of a marketplace.
type Catalog struct {
	Format  string   `json:"format"`
	Plugins []Plugin `json:"plugins"`
}

// Plugin is a plugin with its versions, the newest first.
type Plugin struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
	// A plugin whose versions are all older than these fields has none of the three.
	Description string    `json:"description,omitempty"`
	Issues      string    `json:"issues,omitempty"`
	Logo        string    `json:"logo,omitempty"`
	Category    string    `json:"category"`
	Author      string    `json:"author"`
	License     string    `json:"license"`
	Repository  string    `json:"repository"`
	Versions    []Version `json:"versions"`
}

// Version is a published version of a plugin.
type Version struct {
	Version string `json:"version"`
	Soaig   string `json:"soaig"`
	Commit  string `json:"commit"`
	Path    string `json:"path"`
	// Repository is where the commit is, when the plugin moved to another one since.
	Repository string    `json:"repository,omitempty"`
	Withdrawn  string    `json:"withdrawn,omitempty"`
	Packages   []Package `json:"packages"`
}

// SourceOf is the address of the code of a version, as it was published. Empty when the
// catalog does not say where it is.
func (p *Plugin) SourceOf(v *Version) string {
	if v.Commit == "" || v.Path == "" {
		return ""
	}
	return cmp.Or(v.Repository, p.Repository) + "/tree/" + v.Commit + "/" + v.Path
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
	return ThirdParty(r.Repository)
}

// ThirdParty tells whether a source is somewhere else than in the repositories of Soaig.
func ThirdParty(repository string) bool {
	return !strings.HasPrefix(repository, "https://github.com/soaig-org/")
}

// ErrUnknownPlugin is returned for a name that is not in the catalog.
var ErrUnknownPlugin = errors.New("the marketplace has no plugin")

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
	found, err := c.search(name, version, soaig, platform)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(found, func(r *Release) bool { return r.Package.runsOn(platform) })
	return found[i], nil
}

// FindAll returns the packages of every platform: a control plane may have gateways of
// each.
func (c *Catalog) FindAll(name, version, soaig string) ([]*Release, error) {
	return c.search(name, version, soaig, Platforms...)
}

func (c *Catalog) search(name, version, soaig string, platforms ...string) ([]*Release, error) {
	i := slices.IndexFunc(c.Plugins, func(p Plugin) bool { return p.Name == name })
	if i < 0 {
		return nil, fmt.Errorf("%w %q", ErrUnknownPlugin, name)
	}
	plugin := c.Plugins[i]
	reason := fmt.Errorf("the plugin %s has no version %s", name, version)
	if version == "" {
		reason = fmt.Errorf("no version of the plugin %s works with Soaig %s", name, soaig)
	}
	for _, v := range plugin.Versions {
		if version != "" && v.Version != version {
			continue
		}
		err := v.Usable(soaig, platforms...)
		if err == nil {
			return plugin.releases(v), nil
		}
		if version != "" {
			return nil, fmt.Errorf("%s %s: %w", name, v.Version, err)
		}
	}
	return nil, reason
}

// Select returns a catalog with one version of each of these plugins, written NAME or
// NAME@VERSION: without a version, the newest one that works with this version of Soaig.
// Without names, it holds every plugin that has such a version.
func (c *Catalog) Select(wanted []string, soaig string) (*Catalog, error) {
	kept := &Catalog{Format: c.Format, Plugins: []Plugin{}}
	for _, p := range c.Plugins {
		i := slices.IndexFunc(wanted, func(w string) bool { return w == p.Name || strings.HasPrefix(w, p.Name+"@") })
		if i < 0 && len(wanted) > 0 {
			continue
		}
		version := ""
		if i >= 0 {
			_, version, _ = strings.Cut(wanted[i], "@")
		}
		found, err := c.FindAll(p.Name, version, soaig)
		if err != nil && i < 0 {
			continue
		}
		if err != nil {
			return nil, err
		}
		p.Versions = slices.DeleteFunc(slices.Clone(p.Versions), func(v Version) bool { return v.Version != found[0].Version })
		kept.Plugins = append(kept.Plugins, p)
	}
	return kept, c.requireAll(wanted)
}

func (c *Catalog) requireAll(wanted []string) error {
	for _, w := range wanted {
		name, _, _ := strings.Cut(w, "@")
		if !slices.ContainsFunc(c.Plugins, func(p Plugin) bool { return p.Name == name }) {
			return fmt.Errorf("%w %q", ErrUnknownPlugin, name)
		}
	}
	return nil
}

// Releases returns every package of the catalog.
func (c *Catalog) Releases() []*Release {
	var all []*Release
	for _, p := range c.Plugins {
		for _, v := range p.Versions {
			all = append(all, p.releases(v)...)
		}
	}
	return all
}

func (p Plugin) releases(v Version) []*Release {
	found := make([]*Release, len(v.Packages))
	for i, candidate := range v.Packages {
		found[i] = &Release{Name: p.Name, Version: v.Version, Repository: p.Repository, Package: candidate}
	}
	return found
}

func (p Package) runsOn(platform string) bool {
	return p.Platform == platform || p.Platform == AnyPlatform
}

// Usable returns an error when nobody should install this version with this Soaig, on
// these platforms.
func (v Version) Usable(soaig string, platforms ...string) error {
	if v.Withdrawn != "" {
		return fmt.Errorf("it is withdrawn: %s", v.Withdrawn)
	}
	if err := Supports(v.Soaig, soaig); err != nil {
		return err
	}
	for _, platform := range platforms {
		if !slices.ContainsFunc(v.Packages, func(p Package) bool { return p.runsOn(platform) }) {
			return fmt.Errorf("it has no package for %s", platform)
		}
	}
	return nil
}
