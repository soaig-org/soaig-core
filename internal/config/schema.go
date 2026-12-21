package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"path"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// Manifest is the plugin.yaml file of a plugin.
type Manifest struct {
	Name     string   `yaml:"name" json:"name"`
	Version  string   `yaml:"version" json:"version"`
	Summary  string   `yaml:"summary" json:"summary"`
	Category string   `yaml:"category" json:"category"`
	Priority int      `yaml:"priority" json:"priority"`
	Phases   []string `yaml:"phases" json:"phases"`
	Scopes   []string `yaml:"scopes" json:"scopes"`
	Soaig    string   `yaml:"soaig" json:"soaig"`
}

type schema struct {
	compiled *jsonschema.Schema
	document map[string]any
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
	manifests, err := fs.Glob(folder, "*/plugin.yaml")
	if err != nil {
		return err
	}
	for _, file := range manifests {
		dir := path.Dir(file)
		content, err := fs.ReadFile(folder, file)
		if err != nil {
			return err
		}
		var p plugin
		if err := yaml.Unmarshal(content, &p.manifest); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if p.manifest.Name != dir {
			return fmt.Errorf("%s: name %q does not match its folder", file, p.manifest.Name)
		}
		if _, exists := c.plugins[dir]; exists {
			return fmt.Errorf("%s: plugin %q is already provided", file, dir)
		}
		if p.schema, p.raw, err = loadSchema(folder, dir+"/schema.json"); err != nil {
			return err
		}
		c.plugins[dir] = p
	}
	return nil
}

func loadSchema(files fs.FS, name string) (schema, json.RawMessage, error) {
	content, err := fs.ReadFile(files, name)
	if err != nil {
		return schema{}, nil, err
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
	if err != nil {
		return schema{}, nil, fmt.Errorf("%s: %w", name, err)
	}
	object, ok := document.(map[string]any)
	if !ok {
		return schema{}, nil, fmt.Errorf("%s: not a JSON object", name)
	}
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	compiler.RegisterFormat(&jsonschema.Format{Name: "cidr", Validate: validateCIDR})
	location := "soaig:///" + name
	if err := compiler.AddResource(location, document); err != nil {
		return schema{}, nil, fmt.Errorf("%s: %w", name, err)
	}
	compiled, err := compiler.Compile(location)
	if err != nil {
		return schema{}, nil, fmt.Errorf("%s: %w", name, err)
	}
	return schema{compiled: compiled, document: object}, content, nil
}

// validateCIDR accepts an address or a range of addresses.
func validateCIDR(value any) error {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	if strings.Contains(text, "/") {
		_, err := netip.ParsePrefix(text)
		return err
	}
	address, err := netip.ParseAddr(text)
	if err == nil && address.Zone() != "" {
		err = errors.New("zones are not supported")
	}
	return err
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

// applyDefaults fills in missing properties, at every level that is present.
func applyDefaults(schema map[string]any, value any) {
	switch value := value.(type) {
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		for name, raw := range properties {
			property, _ := raw.(map[string]any)
			current, present := value[name]
			if !present {
				if fallback, ok := property["default"]; ok {
					value[name] = clone(fallback)
				}
				continue
			}
			applyDefaults(property, current)
		}
	case []any:
		if items, ok := schema["items"].(map[string]any); ok {
			for _, item := range value {
				applyDefaults(items, item)
			}
		}
	}
}

// clone copies a default, which would otherwise be shared between documents.
func clone(value any) any {
	switch value := value.(type) {
	case map[string]any:
		copied := make(map[string]any, len(value))
		for k, v := range value {
			copied[k] = clone(v)
		}
		return copied
	case []any:
		copied := make([]any, len(value))
		for i, v := range value {
			copied[i] = clone(v)
		}
		return copied
	default:
		return value
	}
}

var printer = message.NewPrinter(language.English)

func (s schema) validate(entity, prefix string, value any) []Problem {
	err := s.compiled.Validate(value)
	var invalid *jsonschema.ValidationError
	if !errors.As(err, &invalid) {
		return nil
	}
	var problems []Problem
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		location := slices.Clone(e.InstanceLocation)
		text := e.ErrorKind.LocalizedString(printer)
		switch reason := e.ErrorKind.(type) {
		case *kind.PropertyNames:
			// The library reports another location.
			location = nil
			text = fmt.Sprintf("the name %q is not allowed here", reason.Property)
		case *kind.Not:
			text = "this value is not allowed here"
		default:
			for _, cause := range e.Causes {
				walk(cause)
			}
			if len(e.Causes) > 0 {
				return
			}
		}
		if prefix != "" {
			location = append([]string{prefix}, location...)
		}
		problems = append(problems, Problem{
			Entity:  entity,
			Path:    strings.Join(location, "."),
			Message: text,
		})
	}
	walk(invalid)
	return problems
}
