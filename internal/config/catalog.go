package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"github.com/soaig-org/soaig-core/internal/jq"
)

// Manifest is the plugin.yaml file of a plugin.
type Manifest struct {
	Name    string `yaml:"name" json:"name"`
	Version string `yaml:"version" json:"version"`
	Author  string `yaml:"author" json:"author,omitempty"`
	Summary string `yaml:"summary" json:"summary"`
	// Description says more than the summary: for whom, and what to know before.
	Description string `yaml:"description" json:"description,omitempty"`
	// Issues is the address where to report a problem.
	Issues string `yaml:"issues" json:"issues,omitempty"`
	// Source is the address of its code.
	Source   string   `yaml:"source" json:"source,omitempty"`
	Category string   `yaml:"category" json:"category"`
	Priority int      `yaml:"priority" json:"priority"`
	Phases   []string `yaml:"phases" json:"phases"`
	Scopes   []string `yaml:"scopes" json:"scopes"`
	// Protocols of the services that it works with. Without it, HTTP only.
	Protocols []string `yaml:"protocols" json:"protocols,omitempty"`
	// Services that the plugin knows: its configuration may name them, and they then
	// exist without being written. One of the workspace with the same name wins.
	Services map[string]map[string]any `yaml:"services" json:"services,omitempty"`
	// Guard protects the paths of the plugin, unless the workspace does.
	Guard *Guard `yaml:"guard" json:"guard,omitempty"`
	Soaig string `yaml:"soaig" json:"soaig"`
}

type plugin struct {
	manifest Manifest
	schema   schema
	// scoped holds the schema for each scope, when it depends on the scope.
	scoped   map[string]schema
	raw      json.RawMessage
	logo     string
	services map[string]json.RawMessage
	guard    json.RawMessage
}

// scopePaths is the scope of a plugin that has paths of its own.
const scopePaths = "paths"

// Catalog knows the schemas of the entities and of the available plugins.
type Catalog struct {
	entities map[Kind]schema
	plugins  map[string]plugin
}

// PluginInfo describes an available plugin.
type PluginInfo struct {
	Manifest
	Schema json.RawMessage `json:"schema"`
	// Logo is an SVG image.
	Logo string `json:"logo,omitempty"`
}

// LogoFile is the logo of a plugin, in its folder.
const LogoFile = "logo.svg"

// NewCatalog reads entity schemas from schemas/<kind>.json and plugins from
// <name>/plugin.yaml and <name>/schema.json, in each of the plugin folders. A plugin in
// a folder replaces the one with the same name in the folders before it.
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
	if err := c.prepareProvided(); err != nil {
		return nil, err
	}
	return c, nil
}

// PluginFiles are the files of a plugin that the control plane needs.
type PluginFiles struct {
	Manifest, Schema []byte
	// Logo is an SVG image, nil when it has none.
	Logo []byte
	// Filters is the program that checks its filters of jq, nil when it has none.
	Filters []byte
}

// With returns a catalog that also has these plugins, by name. They replace the ones that
// have the same name.
// The error is a *ValidationError when a plugin is at fault.
func (c *Catalog) With(installed map[string]PluginFiles) (*Catalog, error) {
	extended := &Catalog{entities: c.entities, plugins: maps.Clone(c.plugins)}
	for name, files := range installed {
		p, err := parsePlugin(name, files)
		if err != nil {
			return nil, unusable(err)
		}
		extended.plugins[name] = p
	}
	if err := extended.prepareProvided(); err != nil {
		return nil, unusable(err)
	}
	return extended, nil
}

func unusable(err error) error {
	return &ValidationError{Problems: []Problem{{Message: err.Error()}}}
}

func (c *Catalog) addPlugins(folder fs.FS) error {
	manifests, _ := fs.Glob(folder, "*/plugin.yaml") // only a bad pattern fails
	for _, file := range manifests {
		p, err := loadPlugin(folder, file)
		if err != nil {
			return err
		}
		c.plugins[p.manifest.Name] = p
	}
	return nil
}

// loadPlugin reads a manifest and the schema next to it.
func loadPlugin(folder fs.FS, file string) (plugin, error) {
	dir := path.Dir(file)
	manifest, err := fs.ReadFile(folder, file)
	if err != nil {
		return plugin{}, err
	}
	content, err := fs.ReadFile(folder, dir+"/schema.json")
	if err != nil {
		return plugin{}, err
	}
	filters, err := readOptional(folder, dir+"/"+jq.File)
	if err != nil {
		return plugin{}, err
	}
	logo, err := readOptional(folder, dir+"/"+LogoFile)
	if err != nil {
		return plugin{}, err
	}
	return parsePlugin(dir, PluginFiles{Manifest: manifest, Schema: content, Logo: logo, Filters: filters})
}

// readOptional returns nil for a file that does not exist.
func readOptional(folder fs.FS, file string) ([]byte, error) {
	content, err := fs.ReadFile(folder, file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return content, err
}

func parsePlugin(dir string, files PluginFiles) (plugin, error) {
	p := plugin{raw: files.Schema, logo: string(files.Logo)}
	if err := yaml.Unmarshal(files.Manifest, &p.manifest); err != nil {
		return plugin{}, fmt.Errorf("%s/plugin.yaml: %w", dir, err)
	}
	if p.manifest.Name != dir {
		return plugin{}, fmt.Errorf("%s/plugin.yaml: name %q does not match its folder", dir, p.manifest.Name)
	}
	filters, err := jq.New(files.Filters)
	if err != nil {
		return plugin{}, fmt.Errorf("%s: %w", dir, err)
	}
	if p.schema, err = parseSchema(dir+"/schema.json", files.Schema, filters); err != nil {
		return plugin{}, err
	}
	p.scoped, err = p.schema.byScope(dir+"/schema.json", p.manifest.Scopes)
	return p, err
}

// Plugins lists the available plugins by name.
func (c *Catalog) Plugins() []PluginInfo {
	infos := make([]PluginInfo, 0, len(c.plugins))
	for _, p := range c.plugins {
		infos = append(infos, PluginInfo{Manifest: p.manifest, Schema: p.raw, Logo: p.logo})
	}
	slices.SortFunc(infos, func(a, b PluginInfo) int { return strings.Compare(a.Name, b.Name) })
	return infos
}

// Filters returns the program that checks the filters of a plugin. The error is
// jq.ErrMissing when there is no such plugin.
func (c *Catalog) Filters(name string) (*jq.Program, error) {
	p, ok := c.plugins[name]
	if !ok {
		return nil, jq.ErrMissing
	}
	return p.schema.filters, nil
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
	scope, err := scopeOf(object)
	if err != nil {
		return []Problem{{Entity: entity, Path: scopePaths, Message: err.Error()}}
	}
	if !slices.Contains(p.manifest.Scopes, scope) {
		return []Problem{{Entity: entity, Path: scope, Message: p.refuseScope(scope)}}
	}
	s := p.schemaIn(scope)
	config := object["config"].(map[string]any)
	applyDefaults(s.document, config)
	return s.validate(entity, "config", config)
}

func (p plugin) schemaIn(scope string) schema {
	if s, depends := p.scoped[scope]; depends {
		return s
	}
	return p.schema
}

// Convert normalizes a plugin binding that the catalog previous had normalized, with
// another version of the plugin. The defaults of the options that this version does not
// have would refuse it, although nobody chose them: they are left out.
func (c *Catalog) Convert(previous *Catalog, spec []byte) (json.RawMessage, error) {
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec))
	if err != nil {
		return nil, err
	}
	if binding, ok := document.(map[string]any); ok {
		c.dropDefaults(previous, binding)
	}
	if spec, err = json.Marshal(document); err != nil {
		return nil, err
	}
	_, normalized, err := c.Normalize(KindPlugin, spec)
	return normalized, err
}

func (c *Catalog) dropDefaults(previous *Catalog, binding map[string]any) {
	name, _ := binding["plugin"].(string)
	from, known := previous.plugins[name]
	to, exists := c.plugins[name]
	scope, err := scopeOf(binding)
	if known && exists && err == nil {
		dropUnknownDefaults(from.schemaIn(scope).document, to.schemaIn(scope).document, binding["config"])
	}
}

// scopeOf tells where a plugin runs.
func scopeOf(binding map[string]any) (string, error) {
	scope := "global"
	for _, candidate := range []string{"service", "route", "consumer"} {
		if _, ok := binding[candidate]; ok {
			scope = candidate
		}
	}
	if _, ok := binding[scopePaths]; !ok {
		return scope, nil
	}
	if scope != "global" {
		return "", fmt.Errorf("a plugin with paths of its own cannot be limited to a %s", scope)
	}
	return scopePaths, nil
}

func (p plugin) refuseScope(scope string) string {
	switch scope {
	case scopePaths:
		return fmt.Sprintf("plugin %s has no paths of its own", p.manifest.Name)
	case "global":
		return fmt.Sprintf("plugin %s cannot run on everything: set one of %s", p.manifest.Name, strings.Join(p.manifest.Scopes, ", "))
	}
	return fmt.Sprintf("plugin %s cannot be limited to a %s", p.manifest.Name, scope)
}
