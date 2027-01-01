package adminapi

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/marketplace"
)

// offeredPlugin is a plugin of the marketplace, seen from this control plane.
type offeredPlugin struct {
	Name        string `json:"name"`
	Summary     string `json:"summary"`
	Description string `json:"description,omitempty"`
	Issues      string `json:"issues,omitempty"`
	Logo        string `json:"logo,omitempty"`
	Category    string `json:"category"`
	Author      string `json:"author"`
	License     string `json:"license"`
	Repository  string `json:"repository"`
	ThirdParty  bool   `json:"third_party"`
	// Installed is the version that the gateways receive, if any.
	Installed *string          `json:"installed"`
	Versions  []offeredVersion `json:"versions"`
}

type offeredVersion struct {
	Version string `json:"version"`
	Soaig   string `json:"soaig"`
	Source  string `json:"source,omitempty"`
	// Problem tells why this version cannot be installed here.
	Problem string `json:"problem,omitempty"`
}

type installedPlugin struct {
	store.InstalledPlugin
	ThirdParty bool `json:"third_party"`
}

func describeInstalled(p store.InstalledPlugin) installedPlugin {
	return installedPlugin{InstalledPlugin: p, ThirdParty: marketplace.ThirdParty(p.Repository)}
}

func (s *server) listPlugins(w http.ResponseWriter, r *http.Request) error {
	catalog, err := s.Store.Catalog(r.Context())
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"items": catalog.Plugins()})
	return nil
}

func (s *server) listInstalledPlugins(w http.ResponseWriter, r *http.Request) error {
	installed, err := s.Store.InstalledPlugins(r.Context())
	if err != nil {
		return err
	}
	items := make([]installedPlugin, 0, len(installed))
	c := callerOf(r)
	for _, p := range installed {
		// The caller only learns the names of the workspaces that they read.
		if p.Workspaces != nil {
			p.Workspaces = slices.DeleteFunc(p.Workspaces, func(name string) bool { return c.In(name) == "" })
		}
		items = append(items, describeInstalled(p))
	}
	missing, err := s.Store.MissingPlugins(r.Context())
	if err != nil {
		return err
	}
	needed := []string{}
	for workspace, names := range missing {
		if c.In(workspace) != "" {
			needed = append(needed, names...)
		}
	}
	slices.Sort(needed)
	reply(w, http.StatusOK, map[string]any{"items": items, "missing": slices.Compact(needed)})
	return nil
}

// readMarketplace fetches the catalog of the marketplace.
func (s *server) readMarketplace(ctx context.Context) (*marketplace.Catalog, error) {
	if s.Marketplace == "" {
		return nil, &apiError{http.StatusConflict, "marketplace_off", "SOAIG_MARKETPLACE is off: this control plane installs no plugin."}
	}
	catalog, err := s.Marketplace.Catalog(ctx)
	return catalog, s.unreachable(err)
}

// unreachable logs why, which may show an address or a folder, and hides it from the caller.
func (s *server) unreachable(err error) error {
	if err == nil {
		return nil
	}
	s.Logger.Warn("cannot read the marketplace", "error", err)
	return &apiError{http.StatusBadGateway, "marketplace_unreachable", "The control plane cannot read the marketplace. Its log says why."}
}

func (s *server) listMarketplace(w http.ResponseWriter, r *http.Request) error {
	catalog, err := s.readMarketplace(r.Context())
	if err != nil {
		return err
	}
	installed, err := s.Store.InstalledPlugins(r.Context())
	if err != nil {
		return err
	}
	versions := map[string]*string{}
	for _, p := range installed {
		versions[p.Name] = &p.Version
	}
	items := make([]offeredPlugin, 0, len(catalog.Plugins))
	for _, p := range catalog.Plugins {
		items = append(items, offeredPlugin{
			Name: p.Name, Summary: p.Summary, Description: p.Description, Issues: p.Issues, Logo: p.Logo, Category: p.Category, Author: p.Author, License: p.License,
			Repository: p.Repository, ThirdParty: marketplace.ThirdParty(p.Repository),
			Installed: versions[p.Name], Versions: s.offer(&p),
		})
	}
	reply(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *server) offer(p *marketplace.Plugin) []offeredVersion {
	offered := make([]offeredVersion, 0, len(p.Versions))
	for _, v := range p.Versions {
		entry := offeredVersion{Version: v.Version, Soaig: v.Soaig, Source: p.SourceOf(&v)}
		if err := v.Usable(s.Version, marketplace.Platforms...); err != nil {
			entry.Problem = err.Error()
		}
		offered = append(offered, entry)
	}
	return offered
}

// installPlugin installs a version of a plugin, or the newest one that works here.
func (s *server) installPlugin(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Version string `json:"version"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	catalog, err := s.readMarketplace(r.Context())
	if err != nil {
		return err
	}
	releases, err := catalog.FindAll(r.PathValue("name"), body.Version, s.Version)
	if errors.Is(err, marketplace.ErrUnknownPlugin) {
		return notFound("The marketplace has no plugin with this name.")
	}
	if err != nil {
		return invalidField("version", err.Error())
	}
	files, packages, err := s.download(r.Context(), releases)
	if err != nil {
		return err
	}
	first := releases[0]
	saved, err := s.Store.InstallPlugin(r.Context(),
		store.InstalledPlugin{Name: first.Name, Version: first.Version, Repository: first.Repository}, files, packages)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, describeInstalled(saved))
	return nil
}

// download fetches and checks the package of each platform. Their manifests and schemas
// are the same: only what is compiled differs.
func (s *server) download(ctx context.Context, releases []*marketplace.Release) (config.PluginFiles, []store.PluginPackage, error) {
	var files config.PluginFiles
	packages := make([]store.PluginPackage, 0, len(releases))
	for _, release := range releases {
		content, err := s.Marketplace.Package(ctx, release)
		if err != nil {
			return files, nil, s.unreachable(err)
		}
		if files, err = release.Files(content, s.MarketplaceKeys, s.Version); err != nil {
			return files, nil, invalidField("version", err.Error())
		}
		packages = append(packages, store.PluginPackage{
			Platform: release.Package.Platform, SHA256: release.Package.SHA256, Signature: release.Package.Signature, Content: content,
		})
	}
	return files, packages, nil
}

func (s *server) uninstallPlugin(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.UninstallPlugin(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
