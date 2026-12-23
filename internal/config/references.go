package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// entityKeyword marks, in the schema of a plugin, a field that names an entity of the
// same workspace. The only kind is "service", which the plugin then calls with HTTP.
const entityKeyword = "x-soaig-entity"

// reference is a service named by the configuration of a plugin.
type reference struct {
	entity Entity
	path   string
	id     string
}

// addReferences finds the services that the configuration of a plugin names.
func (c *compiler) addReferences(e Entity, spec PluginSpec) {
	c.catalog.plugins[spec.Plugin].schema.references(spec.Config, func(path, name string) {
		id, ok := c.ids[refKey(e.Workspace, KindService, name)]
		if !ok {
			c.fail(e, path, "service %q does not exist", name)
			return
		}
		c.called = append(c.called, reference{entity: e, path: path, id: id})
	})
}

// references calls found for each service that the configuration of a plugin names.
func (s schema) references(config json.RawMessage, found func(path, name string)) {
	var document any
	_ = json.Unmarshal(config, &document) // Normalize has read it already
	walk(s.document, document, "config", found)
}

// services lists the services that the configuration of a plugin names, in order.
func (s schema) services(config json.RawMessage) []string {
	var names []string
	s.references(config, func(_, name string) { names = append(names, name) })
	return names
}

// walk calls found for each value whose schema has the keyword, always in the same order.
func walk(schema map[string]any, value any, path string, found func(path, name string)) {
	switch value := value.(type) {
	case string:
		if schema[entityKeyword] == string(KindService) {
			found(path, value)
		}
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(value)) {
			property, _ := properties[name].(map[string]any)
			walk(property, value[name], path+"."+name, found)
		}
	case []any:
		items, _ := schema["items"].(map[string]any)
		for i, item := range value {
			walk(items, item, fmt.Sprintf("%s.%d", path, i), found)
		}
	}
}

// checkCalled refuses the gRPC services: plugins send them HTTP requests.
func (c *compiler) checkCalled(s *Snapshot) {
	callees := map[string]bool{}
	for _, service := range s.Services {
		callees[service.ID] = service.gRPC()
	}
	for _, r := range c.called {
		if callees[r.id] {
			c.fail(r.entity, r.path, "a gRPC service cannot be used here")
		}
	}
}
