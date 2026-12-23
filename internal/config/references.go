package config

import (
	"encoding/json"
	"fmt"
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
	var config any
	_ = json.Unmarshal(spec.Config, &config) // Normalize has read it already
	walk(c.catalog.plugins[spec.Plugin].schema.document, config, "config", func(path, name string) {
		id, ok := c.ids[refKey(e.Workspace, KindService, name)]
		if !ok {
			c.fail(e, path, "service %q does not exist", name)
			return
		}
		c.called = append(c.called, reference{entity: e, path: path, id: id})
	})
}

// walk calls found for each value whose schema has the keyword.
func walk(schema map[string]any, value any, path string, found func(path, name string)) {
	switch value := value.(type) {
	case string:
		if schema[entityKeyword] == string(KindService) {
			found(path, value)
		}
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		for name, item := range value {
			property, _ := properties[name].(map[string]any)
			walk(property, item, path+"."+name, found)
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
