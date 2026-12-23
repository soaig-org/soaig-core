package config_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/soaig-org/soaig-core/internal/config"
)

func route(workspace, hosts string) *config.Declaration {
	spec := `{"name":"r","service":"s","paths":["/"]` + hosts + `}`
	return &config.Declaration{Entities: map[config.Kind][]config.Entity{
		config.KindService: {{Workspace: workspace, Kind: config.KindService, Name: "s", Spec: json.RawMessage(`{"name":"s","host":"s"}`)}},
		config.KindRoute:   {{Workspace: workspace, Kind: config.KindRoute, Name: "r", Spec: json.RawMessage(spec)}},
	}}
}

func TestHostLimits(t *testing.T) {
	limits := config.HostLimits{
		"shop":   {"shop.example.com", "*.shop.example.com"},
		"team":   {"*.example.org", "both.example.com"},
		"guest":  {"both.example.com"},
		"closed": {},
		"free":   nil,
	}
	for name, c := range map[string]struct{ workspace, hosts, want string }{
		"a host of the list":            {"shop", `,"hosts":["shop.example.com"]`, ""},
		"a host under a wildcard":       {"shop", `,"hosts":["a.b.shop.example.com"]`, ""},
		"the wildcard of the list":      {"shop", `,"hosts":["*.shop.example.com"]`, ""},
		"a wildcard under a wildcard":   {"team", `,"hosts":["*.a.example.org"]`, ""},
		"a host that two lists share":   {"guest", `,"hosts":["both.example.com"]`, ""},
		"no host, with a list":          {"shop", "", ""},
		"no host, with an empty list":   {"closed", "", `route/r: hosts: an administrator gave no host to the workspace "closed"`},
		"a host outside the list":       {"shop", `,"hosts":["shop.example.com","example.com"]`, `route/r: hosts.1: the workspace "shop" may not serve example.com`},
		"a wider wildcard":              {"shop", `,"hosts":["*.example.com"]`, `route/r: hosts.0: the workspace "shop" may not serve *.example.com`},
		"the parent of a wildcard":      {"team", `,"hosts":["example.org"]`, `route/r: hosts.0: the workspace "team" may not serve example.org`},
		"a name that ends the same way": {"team", `,"hosts":["myexample.org"]`, `route/r: hosts.0: the workspace "team" may not serve myexample.org`},
		"an empty list":                 {"closed", `,"hosts":["free.example.net"]`, `route/r: hosts.0: the workspace "closed" may not serve free.example.net`},
		"no list":                       {"free", `,"hosts":["free.example.net","*.example.com"]`, ""},
		"no list and no host":           {"free", "", ""},
		"the host of another":           {"free", `,"hosts":["shop.example.com"]`, `route/r: hosts.0: the workspace "free" may not serve shop.example.com, which is reserved`},
		"a host under another":          {"unknown", `,"hosts":["*.a.shop.example.com"]`, `route/r: hosts.0: the workspace "unknown" may not serve *.a.shop.example.com, which is reserved`},
	} {
		err := limits.Check(entities(route(c.workspace, c.hosts)))
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: got %v", name, err)
		case c.want != "" && problems(t, err) != c.want:
			t.Errorf("%s: got %q", name, problems(t, err))
		}
	}
	if err := limits.Check([]config.Entity{{Kind: config.KindRoute, Spec: json.RawMessage("{")}}); err == nil {
		t.Error("an unreadable route is accepted")
	}
}

func TestCompleteHosts(t *testing.T) {
	limits := config.HostLimits{"shop": {"shop.example.com", "*.shop.example.com"}, "free": nil}
	for name, c := range map[string]struct {
		workspace, hosts string
		want             []string
		follows          bool
	}{
		"a list":               {"shop", "", limits["shop"], true},
		"a list and own hosts": {"shop", `,"hosts":["a.shop.example.com"]`, []string{"a.shop.example.com"}, false},
		"no list":              {"free", "", nil, true},
	} {
		declared := entities(route(c.workspace, c.hosts))
		snapshot, err := catalog(t).Compile(declared, 1)
		if err != nil {
			t.Fatal(err)
		}
		limits.Complete(snapshot)
		if got := snapshot.Routes[0].Hosts; !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v", name, got)
		}
		if config.FollowsHosts(declared, c.workspace) != c.follows || config.FollowsHosts(declared, "other") {
			t.Errorf("%s: wrong about the routes that follow the workspace", name)
		}
	}
}

func TestValidateHosts(t *testing.T) {
	c := catalog(t)
	for _, hosts := range [][]string{nil, {}, {"example.com", "*.example.com", "localhost"}} {
		if err := c.ValidateHosts(hosts); err != nil {
			t.Errorf("%v: got %v", hosts, err)
		}
	}
	for path, hosts := range map[string][]string{
		"hosts.1": {"example.com", "*"},
		"hosts.0": {"Example.com"},
		"hosts":   {"example.com", "example.com"},
	} {
		var invalid *config.ValidationError
		if err := c.ValidateHosts(hosts); !errors.As(err, &invalid) || invalid.Problems[0].Path != path || invalid.Problems[0].Entity != "" {
			t.Errorf("%v: got %+v", hosts, err)
		}
	}
}
