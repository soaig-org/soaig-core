package config_test

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/jq"
	"github.com/soaig-org/soaig-core/plugins"
)

func catalog(t *testing.T) *config.Catalog {
	t.Helper()
	c, err := config.NewCatalog(api.Schemas, plugins.Folders("")...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// problems returns the messages of a validation error, one per line.
func problems(t *testing.T, err error) string {
	t.Helper()
	var invalid *config.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("got %v, want a validation error", err)
	}
	return invalid.Error()
}

func parse(t *testing.T, file string) *config.Declaration {
	t.Helper()
	d, err := catalog(t).ParseFile([]byte("format: soaig/v1\n" + file))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func entities(declarations ...*config.Declaration) []config.Entity {
	var all []config.Entity
	for _, d := range declarations {
		for _, kind := range config.Kinds {
			all = append(all, d.Entities[kind]...)
		}
	}
	return all
}

func compile(t *testing.T, declarations ...*config.Declaration) *config.Snapshot {
	t.Helper()
	s, err := catalog(t).Compile(entities(declarations...), 7)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const complete = `
upstreams:
  - {name: pool, targets: [{host: 10.0.0.1, port: 80}, {host: 10.0.0.2, port: 80, weight: 3}]}
services:
  - {name: orders, host: orders.local, upstream: pool}
  - {name: secure, host: secure.local, protocol: https}
  - {name: other, host: other.local, port: 8080}
routes:
  - {name: orders, service: orders, paths: [/orders]}
  - {name: secure, service: secure, hosts: ["*.example.com"]}
consumers:
  - {name: app, groups: [partners]}
  - {name: batch}
keys:
  - {name: k1, consumer: app, sha256: "` + hash1 + `", expires_at: "2030-01-01T00:00:00Z"}
  - {name: k2, consumer: app, sha256: "` + hash2 + `"}
`

const (
	hash1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hash2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hash3 = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

func TestCompileResolvesReferences(t *testing.T) {
	s := compile(t, parse(t, complete))
	if s.Format != 1 || s.Version != 7 {
		t.Errorf("format %d, version %d", s.Format, s.Version)
	}
	byName := map[string]config.SnapshotService{}
	for _, service := range s.Services {
		byName[service.Name] = service
	}
	if got := s.Upstreams[byName["orders"].Upstream].Targets; len(got) != 2 || got[0].Weight != 1 || got[1].Weight != 3 {
		t.Errorf("targets: %+v", got)
	}
	for name, port := range map[string]int{"orders": 80, "secure": 443, "other": 8080} {
		if byName[name].Port != port {
			t.Errorf("%s: port %d, want %d", name, byName[name].Port, port)
		}
	}
	if s.Routes[0].Name != "orders" || s.Routes[0].Service != byName["orders"].ID || !s.Routes[0].StripPath {
		t.Errorf("route: %+v", s.Routes[0])
	}
	identity := s.Credentials["key-auth"][hash1]
	if s.Consumers[identity.Consumer].Name != "app" || identity.ExpiresAt != 1893456000 {
		t.Errorf("identity: %+v", identity)
	}
	if s.Credentials["key-auth"][hash2].ExpiresAt != 0 {
		t.Error("a key without expiry must not expire")
	}
}

// 0 turns the retries of the service off, so it must not vanish on the way.
func TestCompileKeepsTheLimitsOfARoute(t *testing.T) {
	s := compile(t, parse(t, `
services: [{name: s, host: a.b}]
routes:
  - {name: inherits, service: s, paths: [/a]}
  - {name: replaces, service: s, paths: [/b], retries: 0, connect_timeout: 1, write_timeout: 2, read_timeout: 3}
`))
	for i, want := range []string{"", `,"retries":0,"connect_timeout":1,"write_timeout":2,"read_timeout":3`} {
		got, err := json.Marshal(s.Routes[i].RouteSpec)
		if err != nil || !strings.HasSuffix(string(got), `"preserve_host":false`+want+"}") {
			t.Errorf("%s, %v", got, err)
		}
	}
}

// A gateway serves what does not say that it is disabled: the documents saved before
// this field say nothing.
func TestCompileKeepsWhatIsDisabled(t *testing.T) {
	d := parse(t, `
services: [{name: s, host: a.b, enabled: false}]
routes:
  - {name: off, service: s, paths: [/a], enabled: false}
  - {name: on, service: s, paths: [/b]}
`)
	routes := d.Entities[config.KindRoute]
	routes = append(routes, config.Entity{
		ID: "old", Workspace: config.DefaultWorkspace, Kind: config.KindRoute, Name: "saved-before",
		Spec: json.RawMessage(`{"name":"saved-before","service":"s","paths":["/c"]}`),
	})
	s, err := catalog(t).Compile(append(routes, d.Entities[config.KindService]...), 1)
	if err != nil {
		t.Fatal(err)
	}
	if enabled := s.Services[0].Enabled; enabled == nil || *enabled {
		t.Errorf("service: %+v", s.Services[0])
	}
	for i, want := range []string{`"name":"off","enabled":false,`, `"name":"on","enabled":true,`, `"name":"saved-before","service"`} {
		if got, err := json.Marshal(s.Routes[i].RouteSpec); err != nil || !strings.Contains(string(got), want) {
			t.Errorf("%s, %v, want %s", got, err, want)
		}
	}
}

func TestCompileGRPC(t *testing.T) {
	s := compile(t, parse(t, `
services: [{name: s, protocol: grpcs, host: a.b}, {name: web, host: a.b}]
routes: [{name: r, service: s, paths: [/shop.v1.Orders]}, {name: web, service: web, paths: [/web]}]
plugins:
  - {name: key, plugin: key-auth}
  - {name: firewall, plugin: waf, service: web}
  - {name: "off", plugin: waf, route: r, enabled: false}
`))
	if s.Services[0].Port != 443 || len(s.Routes[0].Plugins) != 1 {
		t.Errorf("got port %d and plugins %+v", s.Services[0].Port, s.Routes[0].Plugins)
	}

	_, err := catalog(t).Compile(entities(parse(t, `
services: [{name: s, protocol: grpc, host: a.b, path: /v1, max_body_size: 10}]
routes: [{name: r, service: s, paths: [/]}]
consumers: [{name: c}]
plugins:
  - {name: firewall, plugin: waf}
  - {name: size, plugin: request-size-limiting, consumer: c, config: {max_bytes: 1}}
`)), 1)
	got := problems(t, err)
	for _, want := range []string{
		"service/s: path: a gRPC service has no path",
		"service/s: max_body_size: a gRPC call is a stream",
		"route/r: service: plugin waf does not work with gRPC",
		"route/r: service: plugin request-size-limiting does not work with gRPC",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestServicesNamedByAPlugin(t *testing.T) {
	compileWith := func(fallbacks string) error {
		_, err := catalog(t).Compile(entities(parse(t, `
services:
  - {name: first, host: a.b}
  - {name: second, host: c.d}
  - {name: calls, host: e.f, protocol: grpc}
plugins: [{name: llm, plugin: llm-proxy, service: first, config: {format: openai, fallbacks: [`+fallbacks+`]}}]
`)), 1)
		return err
	}
	if err := compileWith("{service: second}, {service: first, models: {a: b}}"); err != nil {
		t.Errorf("got %v", err)
	}
	got := problems(t, compileWith("{service: second}, {service: none}, {service: calls}"))
	for _, want := range []string{
		`plugin/llm: config.fallbacks.1.service: service "none" does not exist`,
		"plugin/llm: config.fallbacks.2.service: a gRPC service cannot be used here",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "fallbacks.0") {
		t.Errorf("got %s", got)
	}
}

func TestCompileIsDeterministic(t *testing.T) {
	d := parse(t, complete)
	reversed := entities(d)
	slices.Reverse(reversed)
	first, _ := json.Marshal(compile(t, d))
	other, err := catalog(t).Compile(reversed, 7)
	if err != nil {
		t.Fatal(err)
	}
	if second, _ := json.Marshal(other); string(first) != string(second) {
		t.Error("the order of the entities changes the snapshot")
	}
}

func TestCompileReportsEveryProblem(t *testing.T) {
	d := parse(t, `
services: [{name: s, host: a.b, upstream: none, path: /a//b}]
routes: [{name: r, service: none, paths: [/a/../b]}]
consumers: [{name: c}, {name: d, custom_id: x}, {name: e, custom_id: x}]
keys:
  - {name: k1, consumer: none, sha256: "`+hash1+`"}
  - {name: k2, consumer: c, sha256: "`+hash1+`"}
plugins:
  - {name: a, plugin: prometheus}
  - {name: b, plugin: prometheus}
  - {name: first, plugin: rate-limiting, consumer: c, priority: 5000, enabled: false, config: {limits: [{window: day, limit: 1}]}}
`)
	_, err := catalog(t).Compile(entities(d, d), 1)
	got := problems(t, err)
	for _, want := range []string{
		`service/s: upstream: upstream "none" does not exist`,
		"service/s: path: empty segments are not allowed",
		`route/r: service: service "none" does not exist`,
		"route/r: paths.0: relative segments are not allowed",
		`key/k1: consumer: consumer "none" does not exist`,
		"key/k2: sha256: this key is already in use",
		"plugin/b: plugin/a already runs plugin prometheus in the same scope",
		"plugin/first: priority: a plugin limited to a consumer cannot change the order",
		"consumer/e: custom_id: consumer/d already has this identifier",
		"consumer/c: this name is already used",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if _, err := catalog(t).Compile([]config.Entity{{Kind: config.KindRoute, Name: "x", Spec: []byte("[]")}}, 1); !strings.Contains(problems(t, err), "unreadable") {
		t.Error(err)
	}
}

func TestRestrict(t *testing.T) {
	workspace := func(name string) string {
		return "workspace: " + name + "\nupstreams: [{name: u, targets: [{host: " + name + ", port: 1}]}, {name: unused, targets: [{host: x, port: 1}]}]\n" +
			"services: [{name: s, host: a.b, upstream: u}]\nroutes: [{name: r, service: s, paths: [/" + name + "]}]\n" +
			"consumers: [{name: c}]\nkeys: [{name: k, consumer: c, sha256: " + strings.Repeat(name[:1], 64) + "}]\n" +
			"plugins: [{name: metrics, plugin: prometheus}]\n"
	}
	whole := compile(t, parse(t, workspace("default")), parse(t, workspace("a-team")), parse(t, workspace("b-team")))
	whole.LiftedBans = []config.SnapshotLiftedBan{{Workspace: "a-team", Address: "192.0.2.1", LiftedAt: 1}, {Workspace: "b-team"}}
	whole.Clusters = map[string]config.SnapshotCluster{
		"one": {Workspaces: []string{"a-team"}}, "two": {Workspaces: []string{"b-team", "default"}}, "none": {},
	}
	for cluster, want := range map[string][2]int{"one": {1, 0}, "two": {2, 1}, "none": {0, 0}, "unknown": {0, 0}} {
		part := whole.Restrict(cluster)
		for what, got := range map[string]int{
			"services": len(part.Services), "routes": len(part.Routes), "upstreams": len(part.Upstreams),
			"consumers": len(part.Consumers), "keys": len(part.Credentials["key-auth"]),
		} {
			if got != want[0] {
				t.Errorf("%s: %d %s, want %d", cluster, got, what, want[0])
			}
		}
		if len(part.GlobalPlugins) != want[1] || part.Clusters != nil || part.Version != whole.Version {
			t.Errorf("%s: %+v", cluster, part)
		}
		content, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"default", "a-team", "b-team"} {
			if strings.Contains(string(content), `"workspace":"`+name+`"`) != slices.Contains(whole.Clusters[cluster].Workspaces, name) {
				t.Errorf("%s: %s in %s", cluster, name, content)
			}
		}
	}
}

func TestPluginResolution(t *testing.T) {
	limit := func(name, scope string, n int) string {
		return "  - {name: " + name + ", plugin: rate-limiting, " + scope + "config: {limits: [{window: day, limit: " + strconv.Itoa(n) + "}]}}\n"
	}
	bindings := "plugins:\n" +
		limit("all", "", 1) +
		limit("service", "service: orders, ", 2) +
		limit("route", "route: precise, ", 3) +
		limit("consumer", "consumer: app, ", 4) +
		limit("route-consumer", "route: precise, consumer: app, ", 5) +
		"  - {name: metrics, plugin: prometheus}\n" +
		"  - {name: off, plugin: cors, enabled: false, config: {origins: ['*']}}\n"
	main := parse(t, strings.Replace(complete, "routes:\n", "routes:\n  - {name: precise, service: orders, paths: [/orders/precise]}\n", 1)+bindings)
	team := parse(t, "workspace: team\nservices: [{name: s, host: a.b}]\nroutes: [{name: team, service: s, paths: [/team]}]\n"+
		"plugins: [{name: metrics, plugin: prometheus}]\n")
	s := compile(t, main, team)

	read := func(b *config.SnapshotBinding) int {
		if b == nil {
			return 0
		}
		var c struct{ Limits []struct{ Limit int } }
		if err := json.Unmarshal(b.Config, &c); err != nil {
			t.Fatal(err)
		}
		return c.Limits[0].Limit
	}
	check := func(where string, list []config.SnapshotPlugin, names string, byDefault, forApp int) {
		t.Helper()
		var got []string
		for _, p := range list {
			got = append(got, p.Plugin)
			if p.Plugin != "rate-limiting" {
				continue
			}
			var app int
			for _, b := range p.Consumers {
				app = read(&b)
			}
			if read(p.Default) != byDefault || app != forApp {
				t.Errorf("%s: default %d, consumer %d", where, read(p.Default), app)
			}
		}
		if strings.Join(got, " ") != names {
			t.Errorf("%s: plugins %v, want %s", where, got, names)
		}
	}
	for _, route := range s.Routes {
		switch route.Name {
		case "precise":
			check(route.Name, route.Plugins, "prometheus rate-limiting", 3, 5)
		case "orders":
			check(route.Name, route.Plugins, "prometheus rate-limiting", 2, 4)
		case "secure":
			check(route.Name, route.Plugins, "prometheus rate-limiting", 1, 4)
		case "team":
			check(route.Name, route.Plugins, "prometheus", 0, 0)
		}
	}
	check("global", s.GlobalPlugins, "prometheus rate-limiting", 1, 4)
}

func TestPluginPriority(t *testing.T) {
	s := compile(t, parse(t, complete+`
plugins:
  - {name: all, plugin: rate-limiting, priority: 1100, config: {limits: [{window: day, limit: 1}]}}
  - {name: service, plugin: rate-limiting, service: orders, config: {limits: [{window: day, limit: 2}]}}
  - {name: consumer, plugin: rate-limiting, consumer: app, config: {limits: [{window: day, limit: 3}]}}
`))
	want := map[string]int{"orders": 0, "secure": 1100}
	for _, route := range s.Routes {
		if got := route.Plugins[0].Priority; got != want[route.Name] {
			t.Errorf("%s: priority %d, want %d", route.Name, got, want[route.Name])
		}
	}
	if got := s.GlobalPlugins[0].Priority; got != 1100 {
		t.Errorf("requests without route: priority %d", got)
	}
}

func TestNormalize(t *testing.T) {
	c := catalog(t)
	for _, test := range []struct{ kind, document, want string }{
		{"service", `{"name":"s","host":"a.b"}`, `{"connect_timeout":5000,"enabled":true,"host":"a.b","name":"s","path":"/","protocol":"http","read_timeout":60000,"retries":2,"write_timeout":60000}`},
		{"service", `{"name":"s","host":"a.b","max_body_size":1000}`, `{"connect_timeout":5000,"enabled":true,"host":"a.b","max_body_size":1000,"name":"s","path":"/","protocol":"http","read_timeout":60000,"retries":2,"write_timeout":60000}`},
		{"upstream", `{"name":"u","targets":[{"host":"a","port":1}]}`, `{"name":"u","targets":[{"host":"a","port":1,"weight":1}]}`},
		{"plugin", `{"name":"p","plugin":"prometheus"}`, `{"config":{"per_consumer":false},"enabled":true,"name":"p","plugin":"prometheus"}`},
		{"plugin", `{"name":"p","plugin":"ip-restriction","config":{"allow":["10.0.0.0/8","2001:db8::1"]}}`, `{"config":{"allow":["10.0.0.0/8","2001:db8::1"]},"enabled":true,"name":"p","plugin":"ip-restriction"}`},
		{"plugin", `{"name":"p","plugin":"geoip","config":{"allow":["FR","XK","XX"]}}`, `{"config":{"allow":["FR","XK","XX"]},"enabled":true,"name":"p","plugin":"geoip"}`},
		{"plugin", `{"name":"p","plugin":"pricing","config":{"price":0.00001}}`, `{"config":{"alert_at":0.8,"currency":"EUR","over_budget":"alert","price":0.00001},"enabled":true,"name":"p","plugin":"pricing"}`},
		{"plugin", `{"name":"p","plugin":"pricing","config":{"token_prices":[{"input":1,"output":2}]}}`, `{"config":{"alert_at":0.8,"currency":"EUR","over_budget":"alert","price":0,"token_prices":[{"input":1,"output":2}]},"enabled":true,"name":"p","plugin":"pricing"}`},
		{"plugin", `{"name":"p","plugin":"geoip"}`, `{"config":{},"enabled":true,"name":"p","plugin":"geoip"}`},
		{"plugin", `{"name":"p","plugin":"request-transformer","config":{"headers":{"set":{"X-A":"b"}}}}`, `{"config":{"headers":{"add":{},"remove":[],"set":{"X-A":"b"}}},"enabled":true,"name":"p","plugin":"request-transformer"}`},
		{"plugin", `{"name":"p","plugin":"mock"}`, `{"config":{"delay":0,"headers":{},"status":200},"enabled":true,"name":"p","plugin":"mock"}`},
	} {
		name, got, err := c.Normalize(config.Kind(test.kind), []byte(test.document))
		if err != nil || string(got) != test.want {
			t.Errorf("%s: got %s, %v", name, got, err)
		}
	}
	for _, test := range []struct{ kind, document, want string }{
		{"service", `{`, "invalid JSON"},
		{"service", `[]`, "a JSON object is expected"},
		{"service", `{"name":"s"}`, "service/s: "},
		{"service", `{"name":"s","host":"a b"}`, "service/s: host: "},
		{"service", `{"name":"s","host":"a","extra":1}`, "extra"},
		{"route", `{"name":"r","service":"s"}`, "route/r: "},
		{"route", `{"name":"r","service":"s","paths":["/a\"b"]}`, "paths.0"},
		{"route", `{"name":"r","service":"s","hosts":["a.com\nb"]}`, "hosts.0"},
		{"key", `{"name":"k","consumer":"c","sha256":"zz"}`, "sha256"},
		{"key", `{"name":"k","consumer":"c","sha256":"` + hash3 + `","expires_at":"tomorrow"}`, "expires_at"},
		{"plugin", `{"name":"p","plugin":"nope"}`, `unknown plugin "nope"`},
		{"plugin", `{"name":"p","plugin":"acl","consumer":"c","config":{"allow":["a"]}}`, "plugin acl cannot be limited to a consumer"},
		{"plugin", `{"name":"p","plugin":"rate-limiting"}`, "config"},
		{"plugin", `{"name":"p","plugin":"rate-limiting","config":{"limits":[{"window":"week","limit":1}]}}`, "config.limits.0.window"},
		{"plugin", `{"name":"p","plugin":"rate-limiting","config":{"by":"header","limits":[{"window":"day","limit":1}]}}`, "header_name"},
		{"plugin", `{"name":"p","plugin":"cors","config":{"origins":["*"],"credentials":true}}`, "config"},
		{"plugin", `{"name":"p","plugin":"pricing","config":{"price":-1}}`, "config.price"},
		{"plugin", `{"name":"p","plugin":"pricing","config":{"token_prices":[{"model":"m","input":1}]}}`, "config.token_prices.0"},
		{"plugin", `{"name":"p","plugin":"pricing","config":{"token_prices":[{"model":"a\"b","input":1,"output":1}]}}`, "config.token_prices.0.model"},
		{"plugin", `{"name":"p","plugin":"pricing","config":{"price":1,"currency":"euro"}}`, "config.currency"},
		{"plugin", `{"name":"p","plugin":"geoip","config":{"deny":["UK"]}}`, "config.deny.0: 'UK' is not valid country: the code of this country is GB"},
		{"plugin", `{"name":"p","plugin":"geoip","config":{"allow":["fr"]}}`, "config.allow.0: 'fr' is not valid country: the code of this country is FR"},
		{"plugin", `{"name":"p","plugin":"geoip","config":{"allow":["FR","EU"]}}`, "config.allow.1: 'EU' is not valid country: two letters are expected"},
		{"plugin", `{"name":"p","plugin":"geoip","config":{"allow":["?"]}}`, "config.allow.0"},
		{"plugin", `{"name":"p","plugin":"geoip","config":{"allow":[1]}}`, "config.allow.0"},
		{"plugin", `{"name":"p","plugin":"geoip","config":{"header_name":"X-Forwarded-For"}}`, "config.header_name"},
		{"plugin", `{"name":"p","plugin":"ip-restriction","config":{"allow":["10.0.0.0/33"]}}`, "config.allow.0"},
		{"plugin", `{"name":"p","plugin":"ip-restriction","config":{"deny":["fe80::1%eth0"]}}`, "config.deny.0"},
		{"plugin", `{"name":"p","plugin":"ip-restriction","config":{"deny":[1]}}`, "config.deny.0"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","field":"ARGS","pattern":"("}]}}`, "config.rules.0.pattern"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","field":"ARGS","pattern":"\\w{0,999}"}]}}`, "config.rules.0.pattern"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","field":"ARGS","pattern":1}]}}`, "config.rules.0.pattern"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","field":"ARGS"}]}}`, "config.rules.0"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","field":"ARGS","conditions":[{"field":"ARGS","operator":"equals","values":["a"]}]}]}}`, "config.rules.0.field"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","conditions":[{"field":"OTHER","operator":"equals","values":["a"]}]}]}}`, "config.rules.0.conditions.0.field"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","conditions":[{"field":"ARGS","operator":"is","values":["a"]}]}]}}`, "config.rules.0.conditions.0.operator"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","conditions":[{"field":"ARGS","operator":"matches","values":["("]}]}]}}`, "config.rules.0.conditions.0.values.0"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","conditions":[{"field":"ARGS","operator":"matches","values":["a","b"]}]}]}}`, "config.rules.0.conditions.0.values"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","conditions":[{"field":"CLIENT_IP","operator":"in_range","values":["10.0.0.0/64"]}]}]}}`, "config.rules.0.conditions.0.values.0"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","conditions":[{"field":"ARGS","operator":"in_range","values":["10.0.0.0/8"]}]}]}}`, "config.rules.0.conditions.0.field"},
		{"plugin", `{"name":"p","plugin":"waf","config":{"rules":[{"name":"r","conditions":[{"field":"CLIENT_IP","operator":"equals","values":["10.0.0.1"]}]}]}}`, "config.rules.0.conditions.0.field"},
		{"plugin", `{"name":"p","plugin":"request-transformer","config":{"headers":{"set":{"hOst":"a"}}}}`, `config: the name "hOst" is not allowed here`},
		{"plugin", `{"name":"p","plugin":"request-transformer","config":{"headers":{"set":{"A":"b\r\nC: d"}}}}`, "config.headers.set.A"},
		{"plugin", `{"name":"p","plugin":"response-transformer","config":{"headers":{"remove":["Content-Length"]}}}`, "config.headers.remove.0: this value is not allowed here"},
		{"plugin", `{"name":"p","plugin":"mock","config":{"status":204,"body":"a"}}`, "config"},
		{"plugin", `{"name":"p","plugin":"ban","config":{"never":["10.0.0.0/40"]}}`, "config.never.0"},
		{"plugin", `{"name":"p","plugin":"ban","config":{"abuseipdb":{"score":90}}}`, "config.abuseipdb"},
		{"plugin", `{"name":"p","plugin":"ban","config":{"refusals":1}}`, "config.refusals"},
		{"plugin", `{"name":"p","plugin":"connection-limiting","config":{"connections":0}}`, "config.connections"},
		{"plugin", `{"name":"p","plugin":"redirect","config":{"status":301}}`, "config"},
		{"plugin", `{"name":"p","plugin":"redirect","config":{"host":"a.test/b"}}`, "config.host"},
		{"plugin", `{"name":"p","plugin":"request-validator","service":"s"}`, "config"},
		{"plugin", `{"name":"p","plugin":"request-validator","service":"s","config":{"document":{"swagger":"2.0","paths":{"/":{}}}}}`, "config.document"},
		{"plugin", `{"name":"p","plugin":"tool-acl","service":"s","config":{"rules":[{"tools":["*"]}]}}`, "config.rules.0"},
		{"plugin", `{"name":"p","plugin":"tool-acl","service":"s","config":{"everyone":["*_order"]}}`, "config.everyone.0"},
		{"route", `{"name":"r","service":"s","paths":["/"],"schemes":["ftp"]}`, "schemes.0"},
		{"plugin", `{"name":"p","plugin":"under-attack","config":{"ends_at":"tomorrow"}}`, "config.ends_at"},
		{"plugin", `{"name":"p","plugin":"mock","config":{"status":99}}`, "config.status"},
		{"plugin", `{"name":"p","plugin":"response-cache","service":"s","config":{}}`, "ttl"},
		{"plugin", `{"name":"p","plugin":"response-cache","service":"s","config":{"ttl":60,"rules":[{"name":"r","conditions":[{"field":"REQUEST_BODY","operator":"equals","values":["a"]}]}]}}`, "config.rules.0.conditions.0.field"},
		{"plugin", `{"name":"p","plugin":"response-cache","service":"s","config":{"ttl":60,"rules":[{"name":"r","conditions":[{"field":"ARGS:a","operator":"matches","values":["a"]}]}]}}`, "config.rules.0.conditions.0.operator"},
		{"plugin", `{"name":"p","plugin":"llm-cache","service":"s","config":{}}`, "ttl"},
		{"plugin", `{"name":"p","plugin":"secret-mask","service":"s","config":{"types":["phone"]}}`, "config.types"},
		{"plugin", `{"name":"p","plugin":"semantic-cache","service":"s","config":{"ttl":60,"embeddings":{"provider":"ollama","model":"m"}}}`, "judge"},
		{"plugin", `{"name":"p","plugin":"upstream-auth","service":"s","config":{"secret":"../other/key"}}`, "config.secret"},
		{"plugin", `{"name":"p","plugin":"webhook-signature","service":"s","config":{"provider":"github"}}`, "secret"},
		{"plugin", `{"name":"p","plugin":"upstream-auth","service":"s","config":{"secret":"s","header_name":"Host"}}`, "config.header_name"},
		{"plugin", `{"name":"p","plugin":"upstream-auth","service":"s","config":{"secret":"s","username":"a","query_name":"b"}}`, "config.query_name"},
		{"plugin", `{"name":"p","plugin":"upstream-auth","service":"s","config":{"secret":"s","query_name":"b","scheme":"c"}}`, "config.scheme"},
		{"plugin", `{"name":"p","plugin":"upstream-auth","service":"s","config":{"secret":"s","username":"a","oauth2":{"token_url":"https://a","client_id":"b"}}}`, "config.oauth2"},
	} {
		_, _, err := c.Normalize(config.Kind(test.kind), []byte(test.document))
		if got := problems(t, err); !strings.Contains(got, test.want) {
			t.Errorf("%s: got %q, want %q", test.document, got, test.want)
		}
	}
}

func TestParseFileKeepsDates(t *testing.T) {
	d, err := catalog(t).ParseFile([]byte(`
format: soaig/v1
plugins: [{name: v, plugin: request-transformer, config: {headers: {set: {anthropic-version: 2023-06-01}}}}]
`))
	if err != nil {
		t.Fatal(err)
	}
	if spec := string(d.Entities[config.KindPlugin][0].Spec); !strings.Contains(spec, `"anthropic-version":"2023-06-01"`) {
		t.Errorf("got %s", spec)
	}
}

func TestParseFile(t *testing.T) {
	d := parse(t, "workspace: team\nservices: [{name: s, host: a.b}]\nroutes:\n")
	if d.Workspace != "team" || len(d.Entities[config.KindService]) != 1 {
		t.Errorf("%+v", d)
	}
	if list, present := d.Entities[config.KindRoute]; !present || len(list) != 0 {
		t.Error("an empty section must be present")
	}
	if _, present := d.Entities[config.KindKey]; present {
		t.Error("a missing section must be absent")
	}

	_, err := catalog(t).ParseFile([]byte("workspace: ' '\nthings: []\nroutes: {}\nservices: [{name: s}, 3, {name: t, host: a, x: .nan}]\n"))
	got := problems(t, err)
	for _, want := range []string{`format: must be "soaig/v1"`, "workspace: is not a valid name", "things: unknown section", "routes: a list is expected", "service/s: ", "services[1]: ", "services[2]: "} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if _, err := catalog(t).ParseFile([]byte("a: [")); !strings.Contains(problems(t, err), "invalid YAML") {
		t.Error(err)
	}
}

// Two files share the plugins of a workspace, each one with the names that start with its prefix.
func TestPluginsPrefix(t *testing.T) {
	const services = "services: [{name: s, host: s}]\n"
	const mine, others = "{name: my.new, plugin: mock}", "{name: my.old, plugin: mock}, {name: other, plugin: mock}"
	current := entities(parse(t, services+"plugins: ["+others+"]"))
	d := parse(t, "plugins_prefix: my.\nplugins: ["+mine+"]")
	changes := func() string {
		var got []string
		for _, c := range d.Diff(current) {
			got = append(got, string(c.Action)+" "+c.Name)
		}
		return strings.Join(got, ", ")
	}
	if got := changes(); got != "create my.new, delete my.old" {
		t.Errorf("got %s", got)
	}
	d.Keep = func(e config.Entity) bool { return e.Name == "my.old" }
	if got := changes(); got != "create my.new" {
		t.Errorf("got %s", got)
	}
	for file, want := range map[string]string{
		"plugins_prefix: my.\nplugins: [{name: other, plugin: mock}]": "plugin/other: name: does not start with plugins_prefix",
		"plugins_prefix: /": "plugins_prefix: is not the start of a valid name",
	} {
		if _, err := catalog(t).ParseFile([]byte("format: soaig/v1\n" + file)); err == nil || err.Error() != want {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}

func TestDiff(t *testing.T) {
	before := parse(t, "services: [{name: a, host: a}, {name: b, host: b}, {name: d, host: d}, {name: c, host: c}]\nconsumers: [{name: kept}]")
	current := entities(before)
	for i := range current {
		current[i].ID = "id-" + current[i].Name
	}
	other := current[0]
	other.Workspace, other.ID = "team", "id-team"
	current = append(current, other)

	after := parse(t, "services: [{name: a, host: a}, {name: b, host: changed}, {name: new, host: n}]")
	changes := after.Diff(current)
	var got []string
	for _, c := range changes {
		got = append(got, string(c.Action)+" "+c.Name+" "+c.Entity.ID)
	}
	want := []string{"update b id-b", "create new " + config.StableID("default", config.KindService, "new"), "delete c id-c", "delete d id-d"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	result := config.ApplyChanges(current, changes)
	if again := after.Diff(result); len(again) != 0 {
		t.Errorf("a second diff must be empty: %+v", again)
	}
	if len(result) != 5 { // a, b, new, kept, and the one of the other workspace
		t.Errorf("%d entities: %+v", len(result), result)
	}
	current[0].Spec = []byte("{")
	if len(after.Diff(current)) != 5 {
		t.Error("an unreadable document must be replaced")
	}
}

func TestKinds(t *testing.T) {
	for _, kind := range config.Kinds {
		if got, ok := config.KindFromPlural(kind.Plural()); !ok || got != kind {
			t.Errorf("%s: %s, %v", kind, got, ok)
		}
	}
	for _, bad := range []string{"", "s", "service", "things"} {
		if _, ok := config.KindFromPlural(bad); ok {
			t.Errorf("%q is accepted", bad)
		}
	}
	for name, want := range map[string]bool{"a": true, "A-1.b_c": true, "": false, "-a": false, "a/b": false, "é": false, strings.Repeat("a", 129): false} {
		if config.ValidName(name) != want {
			t.Errorf("ValidName(%q) = %v", name, !want)
		}
	}
}

func TestNewCatalogRefusesBrokenPlugins(t *testing.T) {
	file := func(content string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(content)} }
	manifest := file("name: a")
	for want, folder := range map[string]fstest.MapFS{
		"cannot unmarshal":          {"a/plugin.yaml": file("- a"), "a/schema.json": file("{}")},
		"does not match its folder": {"a/plugin.yaml": file("name: b"), "a/schema.json": file("{}")},
		"does not exist":            {"a/plugin.yaml": manifest},
		"invalid character":         {"a/plugin.yaml": manifest, "a/schema.json": file("x")},
		"not a JSON object":         {"a/plugin.yaml": manifest, "a/schema.json": file("[]")},
		"schema.json":               {"a/plugin.yaml": manifest, "a/schema.json": file(`{"type":3}`)},
	} {
		_, err := config.NewCatalog(api.Schemas, append(plugins.Folders(""), folder)...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	if _, err := config.NewCatalog(fstest.MapFS{}); err == nil {
		t.Error("missing entity schemas must be refused")
	}
}

func TestInstalledPluginReplacesTheOfficialOne(t *testing.T) {
	installed := fstest.MapFS{
		"mock/plugin.yaml": {Data: []byte("name: mock\nversion: 9.0.0")},
		"mock/schema.json": {Data: []byte("{}")},
	}
	c, err := config.NewCatalog(api.Schemas, append(plugins.Folders(""), installed)...)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range c.Plugins() {
		if info.Name == "mock" && info.Version != "9.0.0" {
			t.Errorf("the version is %s", info.Version)
		}
	}
	if got, want := len(c.Plugins()), len(catalog(t).Plugins()); got != want {
		t.Errorf("got %d plugins, want %d", got, want)
	}
}

func TestCatalogWithInstalledPlugins(t *testing.T) {
	bundled := catalog(t)
	files := config.PluginFiles{Manifest: []byte("name: hello\nscopes: [global]"), Schema: []byte("{}")}
	extended, err := bundled.With(map[string]config.PluginFiles{"hello": files})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(extended.Plugins()), len(bundled.Plugins())+1; got != want {
		t.Errorf("got %d plugins, want %d", got, want)
	}
	document := []byte(`{"name":"greet","plugin":"hello"}`)
	if _, _, err := extended.Normalize(config.KindPlugin, document); err != nil {
		t.Error(err)
	}
	if _, _, err := bundled.Normalize(config.KindPlugin, document); err == nil {
		t.Error("the first catalog changed")
	}
	if _, err := bundled.With(map[string]config.PluginFiles{"other": files}); err == nil {
		t.Error("a plugin with the name of another one is accepted")
	}
	if _, err := extended.Filters("hello"); err != nil {
		t.Error(err)
	}
	if _, err := bundled.Filters("hello"); !errors.Is(err, jq.ErrMissing) {
		t.Errorf("got %v", err)
	}
}

func TestConvertToAnOlderVersion(t *testing.T) {
	version := func(option string) *config.Catalog {
		t.Helper()
		schema := `{"additionalProperties":false,"properties":{` + option + `"rules":{"items":{"additionalProperties":false,"properties":{` + option + `"name":{}}}}}}`
		extended, err := catalog(t).With(map[string]config.PluginFiles{
			"hello": {Manifest: []byte("name: hello\nscopes: [global]"), Schema: []byte(schema)},
		})
		if err != nil {
			t.Fatal(err)
		}
		return extended
	}
	older, newer := version(""), version(`"shiny":{"default":{},"properties":{"level":{"default":3}}},"sharp":{},`)
	for options, want := range map[string]string{
		`{"shiny":{},"rules":[{"name":"a","shiny":{"level":3}}]}`: `{"rules":[{"name":"a"}]}`,
		`{"shiny":{"level":4}}`:                                   "",
		`{"rules":[{"shiny":{"level":4}}]}`:                       "",
		`{"sharp":1}`:                                             "",
	} {
		converted, err := older.Convert(newer, []byte(`{"name":"greet","plugin":"hello","config":`+options+`}`))
		if (err == nil) != (want != "") || !strings.Contains(string(converted), want) {
			t.Errorf("%s: got %s, %v", options, converted, err)
		}
	}
	if _, err := older.Convert(newer, []byte("{")); err == nil {
		t.Error("invalid JSON is accepted")
	}
}

func TestManifestsNameTheirAuthor(t *testing.T) {
	for _, info := range catalog(t).Plugins() {
		if info.Author != "Soaig" {
			t.Errorf("%s: the author is %q", info.Name, info.Author)
		}
	}

	// A plugin written before this field has none, and still loads.
	older := fstest.MapFS{
		"older/plugin.yaml": {Data: []byte("name: older")},
		"older/schema.json": {Data: []byte("{}")},
	}
	c, err := config.NewCatalog(api.Schemas, older)
	if err != nil {
		t.Fatal(err)
	}
	if document, err := json.Marshal(c.Plugins()[0]); err != nil || strings.Contains(string(document), "author") {
		t.Errorf("%s, %v", document, err)
	}
}

// The portal and the documentation show the description of each option.
func TestOptionsHaveADescription(t *testing.T) {
	for _, info := range catalog(t).Plugins() {
		var schema option
		if err := json.Unmarshal(info.Schema, &schema); err != nil {
			t.Fatal(err)
		}
		for _, name := range schema.undescribed(info.Name) {
			t.Errorf("%s has no description", name)
		}
		for _, name := range schema.unlabeled(info.Name) {
			t.Errorf("%s: x-soaig-choices does not follow enum, or has no label", name)
		}
	}
}

type option struct {
	Description string
	Const       any
	Enum        []any
	Choices     []struct{ Value, Label string } `json:"x-soaig-choices"`
	Properties  map[string]option
	Items       *option
}

// unlabeled lists the options whose choices in plain words are not the values that they accept.
func (o option) unlabeled(path string) []string {
	var names []string
	var values []any
	for _, choice := range o.Choices {
		if choice.Label != "" {
			values = append(values, choice.Value)
		}
	}
	if len(o.Choices) != len(values) || len(o.Choices) > 0 && o.Enum != nil && !slices.Equal(values, o.Enum) {
		names = append(names, path)
	}
	for name, child := range o.Properties {
		names = append(names, child.unlabeled(path+"."+name)...)
	}
	if o.Items != nil {
		names = append(names, o.Items.unlabeled(path+"[]")...)
	}
	return names
}

// undescribed lists the options under this one, at every level, that say nothing.
func (o option) undescribed(path string) []string {
	var names []string
	for name, child := range o.Properties {
		place := path + "." + name
		// A constant leaves nothing to choose.
		if child.Description == "" && child.Const == nil {
			names = append(names, place)
		}
		names = append(names, child.undescribed(place)...)
	}
	if o.Items != nil {
		names = append(names, o.Items.undescribed(path+"[]")...)
	}
	return names
}

// outsideImage holds the plugins that only the marketplace gives.
const outsideImage = "../../marketplace/plugins"

func completeCatalog(t *testing.T) *config.Catalog {
	t.Helper()
	c, err := config.NewCatalog(api.Schemas, plugins.Folders(outsideImage)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// readOfPlugin reads a file of a plugin, of the image or of the marketplace.
func readOfPlugin(name, file string) ([]byte, error) {
	text, err := os.ReadFile("../../plugins/" + name + "/" + file)
	if errors.Is(err, os.ErrNotExist) {
		return os.ReadFile(outsideImage + "/" + name + "/" + file)
	}
	return text, err
}

func TestPluginsOutsideTheImage(t *testing.T) {
	if err := catalog(t).ValidatePlugins([]string{"compression"}); err == nil {
		t.Error("the control plane knows compression before an administrator installs it")
	}
	for config, want := range map[string]string{`{"encodings":["deflate"]}`: "config.encodings", `{"types":["text/*"]}`: "config.types"} {
		document := `{"name":"p","plugin":"compression","service":"s","config":` + config + `}`
		_, _, err := completeCatalog(t).Normalize("plugin", []byte(document))
		if got := problems(t, err); !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// Every folder explains its plugin: the other README files link to it.
func TestPluginsHaveReadme(t *testing.T) {
	for _, info := range completeCatalog(t).Plugins() {
		text, err := readOfPlugin(info.Name, "README.md")
		if err != nil || !strings.HasPrefix(string(text), "# "+info.Name+"\n") {
			t.Errorf("%s: README.md is missing or does not start with its name", info.Name)
		}
	}
}

// besideRequests names the functions of a handler that are not phases of a request.
var besideRequests = []string{"prepare", "secrets", "init", "every_second", "report"}

// The Go and Lua sides describe the same plugins and the same snapshot.
func TestLuaMatchesManifests(t *testing.T) {
	infos := completeCatalog(t).Plugins()
	if len(infos) != 38 || infos[0].Name != "acl" {
		t.Fatalf("%+v", infos)
	}
	for _, info := range infos {
		source, err := readOfPlugin(info.Name, "handler.lua")
		if err != nil {
			t.Fatal(err)
		}
		header := `name = "` + info.Name + `", version = "` + info.Version + `", priority = ` + strconv.Itoa(info.Priority) + " }"
		if !strings.Contains(string(source), header) {
			t.Errorf("%s: handler.lua does not declare %s", info.Name, header)
		}
		var phases []string
		for _, match := range regexp.MustCompile(`function _M\.(\w+)\(`).FindAllStringSubmatch(string(source), -1) {
			if !slices.Contains(besideRequests, match[1]) {
				phases = append(phases, match[1])
			}
		}
		if !slices.Equal(phases, info.Phases) {
			t.Errorf("%s: phases %v in Lua, %v in the manifest", info.Name, phases, info.Phases)
		}
	}
	source, err := os.ReadFile("../../dataplane/soaig/snapshot.lua")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), "_M.FORMAT = "+strconv.Itoa(config.SnapshotFormat)+"\n") {
		t.Error("snapshot.lua reads another format")
	}
}
