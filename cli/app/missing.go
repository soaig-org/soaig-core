package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/plugins"
)

// pluginMissing lists the plugins that a control plane uses, and that neither this version
// of Soaig nor the control plane brings. It only needs what the Admin API of an older
// version has: people install these plugins before they update.
func pluginMissing(ctx context.Context, args []string, env Env) error {
	flags := newFlags("plugin missing")
	install := flags.Bool("install", false, "install them")
	if err := parse(flags, args, env, 0, 0); err != nil {
		return err
	}
	missing, err := findMissing(ctx, env)
	if err != nil {
		return err
	}
	for _, name := range missing {
		if !*install {
			_, _ = fmt.Fprintln(env.Stdout, name)
			continue
		}
		content, err := callAdmin(ctx, env, call{http.MethodPut, "/v1/installed-plugins/" + url.PathEscape(name), "application/json", []byte("{}")})
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		var installed struct{ Version string }
		if err := json.Unmarshal(content, &installed); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(env.Stdout, "installed: %s %s\n", name, installed.Version)
	}
	return nil
}

func findMissing(ctx context.Context, env Env) ([]string, error) {
	// Without the plugins of SOAIG_PLUGINS_DIR: they are on this machine only.
	catalog, err := config.NewCatalog(api.Schemas, plugins.Folders("")...)
	if err != nil {
		return nil, err
	}
	installed, err := listNamed(ctx, env, "/v1/installed-plugins")
	if err != nil {
		return nil, err
	}
	workspaces, err := listNamed(ctx, env, "/v1/workspaces")
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, workspace := range workspaces {
		bindings, err := listNamed(ctx, env, "/v1/workspaces/"+url.PathEscape(workspace.Name)+"/plugins")
		if err != nil {
			return nil, err
		}
		for _, binding := range bindings {
			brought := slices.ContainsFunc(installed, func(p named) bool { return p.Name == binding.Plugin })
			if !brought && catalog.ValidatePlugins([]string{binding.Plugin}) != nil {
				missing = append(missing, binding.Plugin)
			}
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing), nil
}

// named is what this command reads of the objects of the Admin API.
type named struct{ Name, Plugin string }

func listNamed(ctx context.Context, env Env, path string) ([]named, error) {
	content, err := callAdmin(ctx, env, call{method: http.MethodGet, path: path})
	if err != nil {
		return nil, err
	}
	var list struct{ Items []named }
	return list.Items, json.Unmarshal(content, &list)
}
