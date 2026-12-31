package config

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

var defaultPorts = map[string]int{"http": 80, "https": 443, "grpc": 80, "grpcs": 443}

type compiler struct {
	catalog  *Catalog
	problems []Problem
	ids      map[string]string  // identifiers of the entities, by refKey
	seen     map[string]Entity  // owners of the values that must be unique
	bindings map[string]*scopes // by workspace
	called   []reference        // services that a plugin calls
	budgets  costBudgets
}

// Compile resolves entities into a snapshot. Entities must come from Normalize.
// The error is a *ValidationError.
func (c *Catalog) Compile(entities []Entity, version uint64) (*Snapshot, error) {
	return (&compiler{catalog: c, ids: map[string]string{}, seen: map[string]Entity{}, bindings: map[string]*scopes{}}).compile(entities, version)
}

func (c *compiler) compile(entities []Entity, version uint64) (*Snapshot, error) {
	entities = slices.Concat(entities, c.catalog.Provided(entities))
	slices.SortFunc(entities, compareEntities)
	for _, e := range entities {
		key := refKey(e.Workspace, e.Kind, e.Name)
		if _, exists := c.ids[key]; exists {
			c.failName(e)
		}
		c.ids[key] = e.ID
	}

	s := &Snapshot{
		Version:       version,
		Services:      []SnapshotService{},
		Upstreams:     map[string]UpstreamSpec{},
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
	s.CostBudgets, s.ConsumerCostBudgets = c.budgets.shared, c.budgets.ofConsumers()
	s.trustTargets()
	s.chooseFormat()
	c.checkCalls(s)
	c.checkCalled(s)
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

func (c *compiler) failName(e Entity) {
	if e.ProvidedBy != "" {
		c.fail(e, "name", "a %s already has the name %q, which this plugin gives to its own", e.Kind, e.Name)
		return
	}
	c.fail(e, "", "this name is already used")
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
		s.Upstreams[e.ID] = decode[UpstreamSpec](c, e)
	case KindService:
		s.Services = append(s.Services, c.service(e))
	case KindRoute:
		s.Routes = append(s.Routes, c.route(e))
	case KindConsumer:
		s.Consumers[e.ID] = c.consumer(e)
	case KindKey:
		c.addKey(s, e)
	case KindPlugin:
		c.addBinding(e)
	}
}

func (c *compiler) service(e Entity) SnapshotService {
	spec := decode[ServiceSpec](c, e)
	spec.Upstream = c.lookup(e, KindUpstream, spec.Upstream)
	c.checkPath(e, "path", spec.Path)
	c.checkTLS(e, &spec)
	if spec.Port == 0 {
		spec.Port = defaultPorts[spec.Protocol]
	}
	if spec.gRPC() {
		c.checkCallee(e, spec)
	}
	return SnapshotService{ID: e.ID, Workspace: e.Workspace, ServiceSpec: spec}
}

func (c *compiler) route(e Entity) SnapshotRoute {
	spec := decode[RouteSpec](c, e)
	spec.Service = c.lookup(e, KindService, spec.Service)
	for i, path := range spec.Paths {
		c.checkPath(e, fmt.Sprintf("paths.%d", i), path)
	}
	return SnapshotRoute{ID: e.ID, Workspace: e.Workspace, RouteSpec: spec}
}

func (c *compiler) consumer(e Entity) SnapshotConsumer {
	spec := decode[ConsumerSpec](c, e)
	if spec.CustomID != "" {
		scope := e.Workspace + "/custom_id/" + spec.CustomID
		if other, exists := c.seen[scope]; exists {
			c.fail(e, "custom_id", "%s already has this identifier", other.ref())
		}
		c.seen[scope] = e
	}
	return SnapshotConsumer{ID: e.ID, Workspace: e.Workspace, ConsumerSpec: spec}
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
	if _, known := c.catalog.plugins[spec.Plugin]; !known { // it was uninstalled in the meantime
		c.fail(e, "plugin", "unknown plugin %q", spec.Plugin)
		return
	}
	spec.Service = c.lookup(e, KindService, spec.Service)
	spec.Route = c.lookup(e, KindRoute, spec.Route)
	spec.Consumer = c.lookup(e, KindConsumer, spec.Consumer)
	if spec.Consumer != "" && spec.Priority != 0 {
		c.fail(e, "priority", "a plugin limited to a consumer cannot change the order, which is the same for every client")
	}
	if !spec.Enabled {
		return
	}
	if len(spec.Paths) > 0 && !c.enterRoute(e, &spec) {
		return
	}
	scope := strings.Join([]string{e.Workspace, spec.Plugin, spec.Service, spec.Route, spec.Consumer}, "/")
	if other, exists := c.seen[scope]; exists {
		c.fail(e, "", "%s already runs plugin %s in the same scope", other.ref(), spec.Plugin)
	}
	c.seen[scope] = e
	c.addReferences(e, spec)
	c.budgets.add(e, spec)

	in := c.bindings[e.Workspace]
	if in == nil {
		in = &scopes{service: map[string][]binding{}, route: map[string][]binding{}}
		c.bindings[e.Workspace] = in
	}
	in.add(binding{entity: e, spec: spec})
}

// enterRoute limits a plugin with paths of its own to the route that it brings.
func (c *compiler) enterRoute(e Entity, spec *PluginSpec) bool {
	id, exists := c.ids[refKey(e.Workspace, KindRoute, e.Name)]
	spec.Route = id
	if !exists && len(c.catalog.plugins[spec.Plugin].schema.services(spec.Config)) == 0 {
		c.fail(e, "config", "names no service to send the requests to")
		return false
	}
	return true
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
