package config_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/plugins"
)

const llm = `
plugins:
  - {name: llm, plugin: llm-proxy, paths: [/llm], hosts: [ai.example.com], config: {providers: [
      {provider: openai, models: {fast: a}}, {provider: mistral, models: {fast: b}}]}}
`

// names lists the plugins of the only route.
func names(s *config.Snapshot) string {
	var list []string
	for _, p := range s.Routes[0].Plugins {
		list = append(list, p.Plugin)
	}
	return strings.Join(list, " ")
}

func TestPluginWithItsOwnPaths(t *testing.T) {
	s := compile(t, parse(t, llm))
	if len(s.Services) != 2 || s.Services[0].Host != "api.mistral.ai" || s.Services[1].Host != "api.openai.com" || s.Services[1].Port != 443 {
		t.Fatalf("services: %+v", s.Services)
	}
	route := s.Routes[0]
	if len(s.Routes) != 1 || route.Name != "llm" || route.Service != s.Services[1].ID || !route.StripPath ||
		!slices.Equal(route.Paths, []string{"/llm"}) || !slices.Equal(route.Hosts, []string{"ai.example.com"}) {
		t.Errorf("route: %+v", route)
	}
	if got := names(s); got != "key-auth llm-proxy" {
		t.Errorf("plugins: %s", got)
	}
	if got := string(route.Plugins[0].Default.Config); !strings.Contains(got, `["Authorization","X-API-Key"]`) || !strings.Contains(got, `"hide_credentials":true`) {
		t.Errorf("guard: %s", got)
	}
	// The settings that only exist on a service are not there.
	if got := string(route.Plugins[1].Default.Config); strings.Contains(got, "aliases") {
		t.Errorf("config: %s", got)
	}
}

func TestOthersMayNameWhatAPluginBrings(t *testing.T) {
	s := compile(t, parse(t, llm+`  - {name: quota, plugin: token-budget, route: llm, config: {budgets: [{window: day, tokens: 1}]}}`))
	if got := names(s); got != "key-auth llm-proxy token-budget" {
		t.Errorf("plugins: %s", got)
	}
}

func TestGuardOfTheOwnPaths(t *testing.T) {
	jwt := `plugin: jwt, config: {issuer: "https://a.b", jwks_uri: "https://a.b/keys"}`
	for added, want := range map[string]string{
		`{name: k, plugin: key-auth}`:                                                          "key-auth llm-proxy",
		`{name: k, plugin: key-auth, route: llm, enabled: false}`:                              "llm-proxy",
		`{name: k, plugin: key-auth, route: llm}`:                                              "key-auth llm-proxy",
		`{name: j, ` + jwt + `}`:                                                               "jwt llm-proxy",
		`{name: j, route: llm, ` + jwt + `}`:                                                   "jwt llm-proxy",
		`{name: j, enabled: false, ` + jwt + `}`:                                               "key-auth llm-proxy",
		`{name: j, service: openai, ` + jwt + `}`:                                              "jwt key-auth llm-proxy",
		`{name: o, plugin: llm-proxy, service: openai, config: {format: openai, models: [a]}}`: "key-auth llm-proxy",
	} {
		s := compile(t, parse(t, llm+"  - "+added))
		if got := names(s); got != want {
			t.Errorf("%s: got %s, want %s", added, got, want)
		}
	}
}

func TestServicesOfTheWorkspaceComeFirst(t *testing.T) {
	s := compile(t, parse(t, `services: [{name: openai, host: proxy.local, enabled: false}]`+llm))
	if len(s.Services) != 2 || s.Services[1].Host != "proxy.local" {
		t.Fatalf("services: %+v", s.Services)
	}
	if s.Routes[0].Service != s.Services[0].ID {
		t.Error("the route goes to a service that is turned off")
	}
	s = compile(t, parse(t, `
services: [{name: mine, host: a.b, enabled: false}]
plugins: [{name: llm, plugin: llm-proxy, paths: [/llm], config: {providers: [{provider: mine}]}}]`))
	if len(s.Services) != 1 || s.Routes[0].Service != s.Services[0].ID {
		t.Errorf("services: %+v", s.Services)
	}
}

func TestDisabledPluginKeepsItsPaths(t *testing.T) {
	s := compile(t, parse(t, strings.Replace(llm, "paths:", "enabled: false, paths:", 1)))
	if len(s.Routes) != 1 || *s.Routes[0].Enabled || names(s) != "key-auth" {
		t.Errorf("routes: %+v", s.Routes)
	}
}

func TestProvidedEntitiesNameTheirPlugin(t *testing.T) {
	provided := catalog(t).Provided(entities(parse(t, llm)))
	var got []string
	for _, e := range provided {
		if e.ProvidedBy != "llm" || !json.Valid(e.Spec) {
			t.Errorf("%+v", e)
		}
		got = append(got, string(e.Kind)+"/"+e.Name)
	}
	if want := "service/openai service/mistral route/llm plugin/llm.key-auth"; strings.Join(got, " ") != want {
		t.Errorf("got %v", got)
	}
}

func TestInvalidOwnPaths(t *testing.T) {
	const config = `config: {providers: [{provider: openai}]}`
	for file, want := range map[string]string{
		`plugins: [{name: p, plugin: llm-proxy, ` + config + `}]`:                                                              "plugin/p: global: plugin llm-proxy cannot run on everything: set one of paths, service, route, consumer",
		`plugins: [{name: p, plugin: acl, paths: [/a]}]`:                                                                       "plugin/p: paths: plugin acl has no paths of its own",
		`plugins: [{name: p, plugin: llm-proxy, paths: [/a], route: r, ` + config + `}]`:                                       "plugin/p: paths: a plugin with paths of its own cannot be limited to a route",
		`plugins: [{name: p, plugin: llm-proxy, hosts: [a.b], ` + config + `}]`:                                                "if 'hosts' exists",
		`plugins: [{name: p, plugin: llm-proxy, paths: [/a], config: {format: openai}}]`:                                       "plugin/p: config: missing property 'providers'",
		`plugins: [{name: p, plugin: llm-proxy, service: s, ` + config + `}]`:                                                  "plugin/p: config: missing property 'format'",
		`plugins: [{name: p, plugin: llm-proxy, paths: [/a], config: {providers: [{provider: openai}, {provider: mistral}]}}]`: "plugin/p: config.providers.0: missing property 'models'",
	} {
		_, err := catalog(t).ParseFile([]byte("format: soaig/v1\n" + file))
		if got := problems(t, err); !strings.Contains(got, want) {
			t.Errorf("%s:\ngot  %s\nwant %s", file, got, want)
		}
	}
	for file, want := range map[string]string{
		`plugins: [{name: p, plugin: llm-proxy, paths: [/a], config: {providers: [{provider: nope}]}}]`: `plugin/p: config.providers.0.provider: service "nope" does not exist`,
		`plugins: [{name: p, plugin: llm-proxy, paths: [/a//b], ` + config + `}]`:                       "plugin/p: paths.0: empty segments are not allowed",
		"services: [{name: s, host: a.b}]\nroutes: [{name: p, service: s, paths: [/]}]\n" +
			`plugins: [{name: p, plugin: llm-proxy, paths: [/a], ` + config + `}]`: `plugin/p: name: a route already has the name "p"`,
	} {
		_, err := catalog(t).Compile(entities(parse(t, file)), 1)
		if got := problems(t, err); !strings.Contains(got, want) {
			t.Errorf("%s:\ngot  %s\nwant %s", file, got, want)
		}
	}
}

// The limits of a workspace hold for the paths of a plugin as for a route.
func TestHostsOfTheOwnPaths(t *testing.T) {
	c := catalog(t)
	all := entities(parse(t, llm))
	all = slices.Concat(all, c.Provided(all))
	err := config.HostLimits{"default": {"other.example.com"}}.Check(all)
	if got := problems(t, err); !strings.Contains(got, `plugin/llm: hosts.0: the workspace "default" may not serve ai.example.com`) {
		t.Error(got)
	}
}

// Either plugin may bring a service: which one must not change where requests go.
func TestPluginsAgreeOnServices(t *testing.T) {
	known := map[string]map[string]any{}
	for _, info := range catalog(t).Plugins() {
		for name, service := range info.Services {
			if first, exists := known[name]; exists && !reflect.DeepEqual(first, service) {
				t.Errorf("%s: service %s is %v here and %v elsewhere", info.Name, name, service, first)
			}
			known[name] = service
		}
	}
}

func TestManifestsThatProvide(t *testing.T) {
	load := func(manifest, schema string) (*config.Catalog, error) {
		folder := fstest.MapFS{
			"mine/plugin.yaml": {Data: []byte("name: mine\nscopes: [paths, global]\n" + manifest)},
			"mine/schema.json": {Data: []byte(schema)},
		}
		return config.NewCatalog(api.Schemas, append(plugins.Folders(""), folder)...)
	}
	for _, manifest := range []string{"services: {a: {host: 3}}", "services: {a: {host: .nan}}", "guard: {plugin: nope}"} {
		if _, err := load(manifest, "{}"); err == nil || !strings.Contains(err.Error(), "plugin mine: ") {
			t.Errorf("%s: %v", manifest, err)
		}
	}
	// Only the schema of one scope is wrong.
	schema := `{"properties": {"a": {"x-soaig-scopes": ["paths"]}}, "minProperties": "x"}`
	if _, err := load("", schema); err == nil {
		t.Error("a schema that does not compile is accepted")
	}
	c, err := load("", `{"properties": {"a": {"x-soaig-scopes": ["paths"], "x-soaig-entity": "service"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.ParseFile([]byte("format: soaig/v1\nplugins: [{name: p, plugin: mine, paths: [/a]}]"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Compile(entities(d), 1)
	if got := problems(t, err); got != "plugin/p: config: names no service to send the requests to" {
		t.Error(got)
	}
}
