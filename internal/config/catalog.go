package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

// Manifest is the plugin.yaml file of a plugin.
type Manifest struct {
	Name     string   `yaml:"name" json:"name"`
	Version  string   `yaml:"version" json:"version"`
	Author   string   `yaml:"author" json:"author,omitempty"`
	Summary  string   `yaml:"summary" json:"summary"`
	Category string   `yaml:"category" json:"category"`
	Priority int      `yaml:"priority" json:"priority"`
	Phases   []string `yaml:"phases" json:"phases"`
	Scopes   []string `yaml:"scopes" json:"scopes"`
	// Protocols of the services that it works with. Without it, HTTP only.
	Protocols []string `yaml:"protocols" json:"protocols,omitempty"`
	Soaig     string   `yaml:"soaig" json:"soaig"`
}

type plugin struct {
	manifest Manifest
	schema   schema
	raw      json.RawMessage
}

// Catalog knows the schemas of the entities and of the available plugins.
type Catalog struct {
	entities map[Kind]schema
	plugins  map[string]plugin
}

// PluginInfo describes an available plugin.
type PluginInfo struct {
	Manifest
	Schema json.RawMessage `json:"schema"`
}

// NewCatalog reads entity schemas from schemas/<kind>.json and plugins from
// <name>/plugin.yaml and <name>/schema.json, in each of the plugin folders.
func NewCatalog(entities fs.FS, plugins ...fs.FS) (*Catalog, error) {
	c := &Catalog{entities: map[Kind]schema{}, plugins: map[string]plugin{}}
	for _, kind := range Kinds {
		s, _, err := loadSchema(entities, "schemas/"+string(kind)+".json")
		if err != nil {
			return nil, err
		}
		c.entities[kind] = s
	}

	for _, folder := range plugins {
		if err := c.addPlugins(folder); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (c *Catalog) addPlugins(folder fs.FS) error {
	manifests, _ := fs.Glob(folder, "*/plugin.yaml") // only a bad pattern fails
	for _, file := range manifests {
		p, err := loadPlugin(folder, file)
		if err != nil {
			return err
		}
		name := p.manifest.Name
		if _, exists := c.plugins[name]; exists {
			return fmt.Errorf("%s: plugin %q is already provided", file, name)
		}
		c.plugins[name] = p
	}
	return nil
}

// loadPlugin reads a manifest and the schema next to it.
func loadPlugin(folder fs.FS, file string) (plugin, error) {
	content, err := fs.ReadFile(folder, file)
	if err != nil {
		return plugin{}, err
	}
	var p plugin
	if err := yaml.Unmarshal(content, &p.manifest); err != nil {
		return plugin{}, fmt.Errorf("%s: %w", file, err)
	}
	dir := path.Dir(file)
	if p.manifest.Name != dir {
		return plugin{}, fmt.Errorf("%s: name %q does not match its folder", file, p.manifest.Name)
	}
	p.schema, p.raw, err = loadSchema(folder, dir+"/schema.json")
	return p, err
}

// Plugins lists the available plugins by name.
func (c *Catalog) Plugins() []PluginInfo {
	infos := make([]PluginInfo, 0, len(c.plugins))
	for _, p := range c.plugins {
		infos = append(infos, PluginInfo{Manifest: p.manifest, Schema: p.raw})
	}
	slices.SortFunc(infos, func(a, b PluginInfo) int { return strings.Compare(a.Name, b.Name) })
	return infos
}

// Normalize validates the document of an entity and fills in its defaults. The
// error is a *ValidationError when the document is at fault.
func (c *Catalog) Normalize(kind Kind, spec []byte) (string, json.RawMessage, error) {
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec))
	if err != nil {
		return "", nil, &ValidationError{Problems: []Problem{{Message: "invalid JSON: " + err.Error()}}}
	}
	object, ok := document.(map[string]any)
	if !ok {
		return "", nil, &ValidationError{Problems: []Problem{{Message: "a JSON object is expected"}}}
	}
	name, _ := object["name"].(string)
	entity := string(kind)
	if name != "" {
		entity += "/" + name
	}

	s := c.entities[kind]
	applyDefaults(s.document, object)
	if problems := s.validate(entity, "", object); len(problems) > 0 {
		return name, nil, &ValidationError{Problems: problems}
	}
	if kind == KindPlugin {
		if problems := c.normalizeBinding(entity, object); len(problems) > 0 {
			return name, nil, &ValidationError{Problems: problems}
		}
	}
	normalized, err := json.Marshal(object)
	return name, normalized, err
}

// normalizeBinding checks a plugin binding against the plugin it names.
func (c *Catalog) normalizeBinding(entity string, object map[string]any) []Problem {
	name := object["plugin"].(string)
	p, ok := c.plugins[name]
	if !ok {
		return []Problem{{Entity: entity, Path: "plugin", Message: fmt.Sprintf("unknown plugin %q", name)}}
	}
	scope := "global"
	for _, candidate := range []string{"service", "route", "consumer"} {
		if _, ok := object[candidate]; ok {
			scope = candidate
		}
	}
	if !slices.Contains(p.manifest.Scopes, scope) {
		return []Problem{{Entity: entity, Path: scope, Message: fmt.Sprintf("plugin %s cannot be limited to a %s", name, scope)}}
	}
	config := object["config"].(map[string]any)
	applyDefaults(p.schema.document, config)
	return p.schema.validate(entity, "config", config)
}
