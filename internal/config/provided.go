package config

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Guard is a plugin that protects the paths of another one.
type Guard struct {
	Plugin string         `yaml:"plugin" json:"plugin"`
	Config map[string]any `yaml:"config" json:"config,omitempty"`
	// Unless names the plugins that make it useless where they run.
	Unless []string `yaml:"unless" json:"unless,omitempty"`
}

// prepareProvided checks what the manifests of the plugins provide, and fills in the
// defaults, once every plugin is known.
func (c *Catalog) prepareProvided() error {
	for name, p := range c.plugins {
		p.services = map[string]json.RawMessage{}
		for service, document := range p.manifest.Services {
			raw, err := c.normalizeProvided(KindService, service, document)
			if err != nil {
				return fmt.Errorf("plugin %s: %w", name, err)
			}
			p.services[service] = raw
		}
		if guard := p.manifest.Guard; guard != nil {
			raw, err := c.normalizeProvided(KindPlugin, name, map[string]any{"plugin": guard.Plugin, "config": guard.Config})
			if err != nil {
				return fmt.Errorf("plugin %s: %w", name, err)
			}
			p.guard = raw
		}
		c.plugins[name] = p
	}
	return nil
}

func (c *Catalog) normalizeProvided(kind Kind, name string, fields map[string]any) (json.RawMessage, error) {
	document := map[string]any{"name": name}
	for field, value := range fields {
		document[field] = value
	}
	raw, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	_, spec, err := c.Normalize(kind, raw)
	return spec, err
}

// provider finds what the plugins provide beside the entities that people wrote.
type provider struct {
	catalog  *Catalog
	bindings map[string][]PluginSpec // by workspace
	services map[string]Entity       // by refKey
	provided []Entity
}

// Provided returns the entities that the plugins of the configuration bring: the
// services that they know, the route of the ones that have paths, and its guard. They
// are never stored. Entities must come from Normalize.
func (c *Catalog) Provided(entities []Entity) []Entity {
	p := provider{catalog: c, bindings: map[string][]PluginSpec{}, services: map[string]Entity{}}
	var owners []Entity
	for _, e := range entities {
		switch e.Kind {
		case KindService:
			p.services[refKey(e.Workspace, e.Kind, e.Name)] = e
		case KindPlugin:
			owners = append(owners, e)
			p.bindings[e.Workspace] = append(p.bindings[e.Workspace], read[PluginSpec](e))
		}
	}
	// Two plugins may need the same service: the order decides which one brings it.
	slices.SortFunc(owners, compareEntities)
	for _, owner := range owners {
		p.provide(owner, read[PluginSpec](owner))
	}
	return p.provided
}

// read decodes a document that Normalize has already read.
func read[T any](e Entity) T {
	var spec T
	_ = json.Unmarshal(e.Spec, &spec)
	return spec
}

func (p *provider) add(owner Entity, kind Kind, name string, spec any) Entity {
	raw, _ := json.Marshal(spec) // documents and specs only
	e := Entity{ID: StableID(owner.Workspace, kind, name), Workspace: owner.Workspace, Kind: kind, Name: name, Spec: raw, ProvidedBy: owner.Name}
	p.provided = append(p.provided, e)
	return e
}

func (p *provider) provide(owner Entity, spec PluginSpec) {
	plugin := p.catalog.plugins[spec.Plugin]
	names := plugin.schema.services(spec.Config)
	for _, name := range names {
		key := refKey(owner.Workspace, KindService, name)
		_, exists := p.services[key]
		if document, known := plugin.services[name]; known && !exists {
			p.services[key] = p.add(owner, KindService, name, document)
		}
	}
	service := p.destination(owner.Workspace, names)
	if len(spec.Paths) == 0 || service == "" {
		return
	}
	p.add(owner, KindRoute, owner.Name, RouteSpec{
		Name: owner.Name, Enabled: &spec.Enabled, Service: service, Hosts: spec.Hosts, Paths: spec.Paths, StripPath: true,
	})
	if guard := plugin.manifest.Guard; guard != nil && !p.guarded(owner, *guard) {
		binding := read[PluginSpec](Entity{Spec: plugin.guard})
		binding.Name, binding.Route = owner.Name+"."+guard.Plugin, owner.Name
		p.add(owner, KindPlugin, binding.Name, binding)
	}
}

// destination returns the first service that is not turned off, or the first one. It
// is empty when none exists: the compiler then reports the names.
func (p *provider) destination(workspace string, names []string) string {
	first := ""
	for _, name := range names {
		e, exists := p.services[refKey(workspace, KindService, name)]
		if !exists {
			continue
		}
		if enabled := read[ServiceSpec](e).Enabled; enabled == nil || *enabled {
			return name
		}
		if first == "" {
			first = name
		}
	}
	return first
}

// guarded tells whether someone decided how the route of a plugin is protected: with
// the same plugin on this route, even turned off, or with another that runs there.
func (p *provider) guarded(owner Entity, guard Guard) bool {
	return slices.ContainsFunc(p.bindings[owner.Workspace], func(b PluginSpec) bool {
		if b.Plugin == guard.Plugin {
			return b.Route == owner.Name
		}
		everywhere := b.Route == "" && b.Service == "" && b.Consumer == "" && len(b.Paths) == 0
		return b.Enabled && slices.Contains(guard.Unless, b.Plugin) && (everywhere || b.Route == owner.Name)
	})
}
