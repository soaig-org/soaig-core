package config

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// SnapshotFormat is the version of the document read by the gateway. It must
// match FORMAT in dataplane/soaig/snapshot.lua.
const SnapshotFormat = 1

// DefaultWorkspace always exists. Its plugins without scope also run on requests
// that match no route.
const DefaultWorkspace = "default"

// Snapshot is a complete configuration with every reference resolved, so that a
// gateway only reads tables while it serves requests.
type Snapshot struct {
	Format        int                                    `json:"format"`
	Version       uint64                                 `json:"version"`
	Services      []SnapshotService                      `json:"services"`
	Upstreams     map[string]SnapshotUpstream            `json:"upstreams"`
	Routes        []SnapshotRoute                        `json:"routes"`
	Consumers     map[string]SnapshotConsumer            `json:"consumers"`
	Credentials   map[string]map[string]SnapshotIdentity `json:"credentials"`
	GlobalPlugins []SnapshotPlugin                       `json:"global_plugins"`
}

// SnapshotService is a service in a snapshot. Upstream is an identifier.
type SnapshotService struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	ServiceSpec
}

// SnapshotUpstream is a set of addresses.
type SnapshotUpstream struct {
	Targets []Target `json:"targets"`
}

// SnapshotRoute is a route with its plugins resolved. Service is an identifier.
type SnapshotRoute struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	RouteSpec
	Plugins []SnapshotPlugin `json:"plugins,omitempty"`
}

// SnapshotConsumer is a consumer in a snapshot.
type SnapshotConsumer struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	ConsumerSpec
}

// SnapshotIdentity links a credential to its consumer.
type SnapshotIdentity struct {
	Name     string `json:"name"`
	Consumer string `json:"consumer"`
	// ExpiresAt is in Unix seconds.
	ExpiresAt int64 `json:"expires_at,omitempty"`
}

// SnapshotPlugin is a plugin to run on a route: the configuration that applies
// by default, and the ones that replace it for some consumers.
type SnapshotPlugin struct {
	Plugin    string                     `json:"plugin"`
	Default   *SnapshotBinding           `json:"default,omitempty"`
	Consumers map[string]SnapshotBinding `json:"consumers,omitempty"`
}

// SnapshotBinding is the configuration of a plugin binding.
type SnapshotBinding struct {
	ID     string          `json:"id"`
	Config json.RawMessage `json:"config"`
}

type binding struct {
	entity Entity
	spec   PluginSpec
}

// scopes indexes the bindings of a workspace, so that resolving a route does not
// read the bindings of the others.
type scopes struct {
	global  []binding
	service map[string][]binding
	route   map[string][]binding
}

type compiler struct {
	problems []Problem
	ids      map[string]string
	seen     map[string]Entity
	bindings map[string]*scopes
}

// Compile resolves entities into a snapshot. Entities must come from
// Catalog.Normalize. The error is a *ValidationError.
func Compile(entities []Entity, version uint64) (*Snapshot, error) {
	c := &compiler{ids: map[string]string{}, seen: map[string]Entity{}, bindings: map[string]*scopes{}}
	entities = slices.Clone(entities)
	slices.SortFunc(entities, func(a, b Entity) int {
		return cmp.Or(strings.Compare(a.Workspace, b.Workspace), strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.Name, b.Name))
	})
	for _, e := range entities {
		key := refKey(e.Workspace, e.Kind, e.Name)
		if _, exists := c.ids[key]; exists {
			c.fail(e, "", "this name is already used")
		}
		c.ids[key] = e.ID
	}

	s := &Snapshot{
		Format:        SnapshotFormat,
		Version:       version,
		Services:      []SnapshotService{},
		Upstreams:     map[string]SnapshotUpstream{},
		Routes:        []SnapshotRoute{},
		Consumers:     map[string]SnapshotConsumer{},
		Credentials:   map[string]map[string]SnapshotIdentity{"key-auth": {}},
		GlobalPlugins: []SnapshotPlugin{},
	}
	for _, e := range entities {
		c.add(s, e)
	}
	for i, route := range s.Routes {
		s.Routes[i].Plugins = resolve(c.bindings[route.Workspace], route.Service, route.ID)
	}
	s.GlobalPlugins = append(s.GlobalPlugins, resolve(c.bindings[DefaultWorkspace], "", "")...)

	if len(c.problems) > 0 {
		return nil, &ValidationError{Problems: c.problems}
	}
	return s, nil
}

func refKey(workspace string, kind Kind, name string) string {
	return workspace + "/" + string(kind) + "/" + name
}

func (c *compiler) fail(e Entity, path, format string, args ...any) {
	c.problems = append(c.problems, Problem{Entity: e.ref(), Path: path, Message: fmt.Sprintf(format, args...)})
}

// lookup returns the identifier of a referenced entity of the same workspace.
func (c *compiler) lookup(e Entity, kind Kind, name string) string {
	if name == "" {
		return ""
	}
	id, ok := c.ids[refKey(e.Workspace, kind, name)]
	if !ok {
		c.fail(e, string(kind), "%s %q does not exist", kind, name)
	}
	return id
}

func decode[T any](c *compiler, e Entity) T {
	var spec T
	if err := json.Unmarshal(e.Spec, &spec); err != nil {
		c.fail(e, "", "unreadable document: %v", err)
	}
	return spec
}

func (c *compiler) add(s *Snapshot, e Entity) {
	switch e.Kind {
	case KindUpstream:
		s.Upstreams[e.ID] = SnapshotUpstream{Targets: decode[UpstreamSpec](c, e).Targets}
	case KindService:
		spec := decode[ServiceSpec](c, e)
		spec.Upstream = c.lookup(e, KindUpstream, spec.Upstream)
		c.checkPath(e, "path", spec.Path)
		if spec.Port == 0 {
			spec.Port = 80
			if spec.Protocol == "https" {
				spec.Port = 443
			}
		}
		s.Services = append(s.Services, SnapshotService{ID: e.ID, Workspace: e.Workspace, ServiceSpec: spec})
	case KindRoute:
		spec := decode[RouteSpec](c, e)
		spec.Service = c.lookup(e, KindService, spec.Service)
		for i, path := range spec.Paths {
			c.checkPath(e, fmt.Sprintf("paths.%d", i), path)
		}
		s.Routes = append(s.Routes, SnapshotRoute{ID: e.ID, Workspace: e.Workspace, RouteSpec: spec})
	case KindConsumer:
		spec := decode[ConsumerSpec](c, e)
		if spec.CustomID != "" {
			scope := e.Workspace + "/custom_id/" + spec.CustomID
			if other, exists := c.seen[scope]; exists {
				c.fail(e, "custom_id", "%s already has this identifier", other.ref())
			}
			c.seen[scope] = e
		}
		s.Consumers[e.ID] = SnapshotConsumer{ID: e.ID, Workspace: e.Workspace, ConsumerSpec: spec}
	case KindKey:
		c.addKey(s, e)
	case KindPlugin:
		c.addBinding(e)
	}
}

func (c *compiler) addKey(s *Snapshot, e Entity) {
	spec := decode[KeySpec](c, e)
	identity := SnapshotIdentity{Name: spec.Name, Consumer: c.lookup(e, KindConsumer, spec.Consumer)}
	if spec.ExpiresAt != nil {
		identity.ExpiresAt = spec.ExpiresAt.Unix()
	}
	keys := s.Credentials["key-auth"]
	if _, exists := keys[spec.SHA256]; exists {
		c.fail(e, "sha256", "this key is already in use")
	}
	keys[spec.SHA256] = identity
}

func (c *compiler) addBinding(e Entity) {
	spec := decode[PluginSpec](c, e)
	spec.Service = c.lookup(e, KindService, spec.Service)
	spec.Route = c.lookup(e, KindRoute, spec.Route)
	spec.Consumer = c.lookup(e, KindConsumer, spec.Consumer)
	if !spec.Enabled {
		return
	}
	scope := strings.Join([]string{e.Workspace, spec.Plugin, spec.Service, spec.Route, spec.Consumer}, "/")
	if other, exists := c.seen[scope]; exists {
		c.fail(e, "", "%s already runs plugin %s in the same scope", other.ref(), spec.Plugin)
	}
	c.seen[scope] = e

	in := c.bindings[e.Workspace]
	if in == nil {
		in = &scopes{service: map[string][]binding{}, route: map[string][]binding{}}
		c.bindings[e.Workspace] = in
	}
	b := binding{entity: e, spec: spec}
	switch {
	case spec.Route != "":
		in.route[spec.Route] = append(in.route[spec.Route], b)
	case spec.Service != "":
		in.service[spec.Service] = append(in.service[spec.Service], b)
	default:
		in.global = append(in.global, b)
	}
}

// checkPath refuses the paths that no normalized request can match.
func (c *compiler) checkPath(e Entity, field, path string) {
	if strings.Contains(path, "//") {
		c.fail(e, field, "empty segments are not allowed")
	}
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			c.fail(e, field, "relative segments are not allowed")
		}
	}
}

// resolve keeps the most specific binding of each plugin for a route, once
// without consumer and once per consumer: route, then service, then workspace.
func resolve(in *scopes, service, route string) []SnapshotPlugin {
	if in == nil {
		return nil
	}
	chosen := map[string]*SnapshotPlugin{}
	// From the least to the most specific: the last one wins.
	for _, bindings := range [][]binding{in.global, in.service[service], in.route[route]} {
		for _, b := range bindings {
			p := chosen[b.spec.Plugin]
			if p == nil {
				p = &SnapshotPlugin{Plugin: b.spec.Plugin}
				chosen[b.spec.Plugin] = p
			}
			resolved := SnapshotBinding{ID: b.entity.ID, Config: b.spec.Config}
			if b.spec.Consumer == "" {
				p.Default = &resolved
				continue
			}
			if p.Consumers == nil {
				p.Consumers = map[string]SnapshotBinding{}
			}
			p.Consumers[b.spec.Consumer] = resolved
		}
	}

	plugins := make([]SnapshotPlugin, 0, len(chosen))
	for _, p := range chosen {
		plugins = append(plugins, *p)
	}
	slices.SortFunc(plugins, func(a, b SnapshotPlugin) int { return strings.Compare(a.Plugin, b.Plugin) })
	return plugins
}
