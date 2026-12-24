package config_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/soaig-org/soaig-core/internal/config"
)

func TestPluginLimits(t *testing.T) {
	limits := config.PluginLimits{"shop": {"cors", "key-auth"}, "closed": {}, "free": nil}
	for name, c := range map[string]struct{ workspace, spec, want string }{
		"a plugin of the list":      {"shop", `{"plugin":"cors"}`, ""},
		"a plugin outside the list": {"shop", `{"plugin":"waf"}`, `plugin/p: plugin: the workspace "shop" may not use the plugin waf`},
		"a disabled plugin":         {"shop", `{"plugin":"waf","enabled":false}`, `plugin/p: plugin: the workspace "shop" may not use the plugin waf`},
		"an empty list":             {"closed", `{"plugin":"cors"}`, `plugin/p: plugin: the workspace "closed" may not use the plugin cors`},
		"no list":                   {"free", `{"plugin":"waf"}`, ""},
		"an unknown workspace":      {"other", `{"plugin":"waf"}`, ""},
	} {
		err := limits.Check([]config.Entity{
			{Workspace: c.workspace, Kind: config.KindService, Name: "s"},
			{Workspace: c.workspace, Kind: config.KindPlugin, Name: "p", Spec: json.RawMessage(c.spec)},
		})
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: got %v", name, err)
		case c.want != "" && problems(t, err) != c.want:
			t.Errorf("%s: got %q", name, problems(t, err))
		}
	}
	if err := limits.Check([]config.Entity{{Workspace: "shop", Kind: config.KindPlugin, Spec: json.RawMessage("{")}}); err == nil {
		t.Error("an unreadable plugin is accepted")
	}
}

func TestValidatePlugins(t *testing.T) {
	c := catalog(t)
	for _, names := range [][]string{nil, {}, {"cors", "key-auth"}} {
		if err := c.ValidatePlugins(names); err != nil {
			t.Errorf("%v: got %v", names, err)
		}
	}
	for path, names := range map[string][]string{
		"plugins.0": {"none", "cors"},
		"plugins.1": {"cors", "cors"},
	} {
		var invalid *config.ValidationError
		if err := c.ValidatePlugins(names); !errors.As(err, &invalid) || invalid.Problems[0].Path != path {
			t.Errorf("%v: got %+v", names, err)
		}
	}
}
