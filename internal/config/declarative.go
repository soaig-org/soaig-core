package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// FileFormat identifies declarative files.
const FileFormat = "soaig/v1"

const maxNameLength = 128

// Declaration is the content of a declarative file: the wanted state of a
// workspace. A kind that is absent from the file is left alone. A kind that is
// present is complete: what the file does not list must not exist.
type Declaration struct {
	Workspace string
	Entities  map[Kind][]Entity
	// PluginsPrefix limits the file to the plugins whose name starts like this. The others
	// are left alone.
	PluginsPrefix string
	// Keep tells the entities that somebody else writes, and that the file cannot remove.
	Keep func(Entity) bool
}

// ParseFile reads a YAML or JSON declarative file.
func (c *Catalog) ParseFile(content []byte) (*Declaration, error) {
	d, document, problems := readFile(content)
	for _, section := range slices.Sorted(maps.Keys(document)) {
		if section == "format" || section == "workspace" || section == "plugins_prefix" {
			continue
		}
		problems = append(problems, c.parseSection(d, section, document[section])...)
	}
	problems = append(problems, d.checkPrefix()...)
	if len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}
	return d, nil
}

// WorkspaceOf returns the workspace of a declarative file, without a look at its entities:
// only the control plane knows the plugins that it installed.
func WorkspaceOf(content []byte) (string, error) {
	d, _, problems := readFile(content)
	if len(problems) > 0 {
		return "", &ValidationError{Problems: problems}
	}
	return d.Workspace, nil
}

// readFile returns a declaration without its entities, and the document that holds them.
func readFile(content []byte) (*Declaration, map[string]any, []Problem) {
	d := &Declaration{Workspace: DefaultWorkspace, Entities: map[Kind][]Entity{}}
	var document map[string]any
	if err := DecodeYAML(content, &document); err != nil {
		return d, nil, []Problem{{Message: "invalid YAML: " + err.Error()}}
	}
	return d, document, d.parseHeader(document)
}

func (d *Declaration) parseHeader(document map[string]any) []Problem {
	var problems []Problem
	if document["format"] != FileFormat {
		problems = append(problems, Problem{Path: "format", Message: fmt.Sprintf("must be %q", FileFormat)})
	}
	if workspace, ok := document["workspace"]; ok {
		name, _ := workspace.(string)
		if !ValidName(name) {
			problems = append(problems, Problem{Path: "workspace", Message: "is not a valid name"})
		}
		d.Workspace = name
	}
	if prefix, ok := document["plugins_prefix"]; ok {
		d.PluginsPrefix, _ = prefix.(string)
		if !ValidName(d.PluginsPrefix) {
			problems = append(problems, Problem{Path: "plugins_prefix", Message: "is not the start of a valid name"})
		}
	}
	return problems
}

// checkPrefix refuses the plugins that the file says it does not hold.
func (d *Declaration) checkPrefix() []Problem {
	var problems []Problem
	for _, e := range d.Entities[KindPlugin] {
		if !strings.HasPrefix(e.Name, d.PluginsPrefix) {
			problems = append(problems, Problem{Entity: e.ref(), Path: "name", Message: "does not start with plugins_prefix"})
		}
	}
	return problems
}

// keeps tells whether the declaration leaves an entity alone.
func (d *Declaration) keeps(e Entity) bool {
	if e.Kind == KindPlugin && !strings.HasPrefix(e.Name, d.PluginsPrefix) {
		return true
	}
	return d.Keep != nil && d.Keep(e)
}

// parseSection adds the entities of one kind to the declaration. An empty section
// is declared too: it means that no such entity must exist.
func (c *Catalog) parseSection(d *Declaration, section string, content any) []Problem {
	kind, ok := KindFromPlural(section)
	if !ok {
		return []Problem{{Path: section, Message: "unknown section"}}
	}
	items, ok := content.([]any)
	if !ok && content != nil {
		return []Problem{{Path: section, Message: "a list is expected"}}
	}
	var problems []Problem
	d.Entities[kind] = []Entity{}
	for i, item := range items {
		entity, err := c.parseItem(d.Workspace, kind, item)
		if err != nil {
			problems = append(problems, locate(err, kind, fmt.Sprintf("%s[%d]", section, i))...)
			continue
		}
		d.Entities[kind] = append(d.Entities[kind], entity)
	}
	return problems
}

// locate gives the position of an item to the problems that have no name to show.
func locate(err error, kind Kind, position string) []Problem {
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		return []Problem{{Entity: position, Message: err.Error()}}
	}
	located := slices.Clone(invalid.Problems)
	for i, p := range located {
		if p.Entity == "" || p.Entity == string(kind) {
			located[i].Entity = position
		}
	}
	return located
}

func (c *Catalog) parseItem(workspace string, kind Kind, item any) (Entity, error) {
	raw, err := json.Marshal(item)
	if err != nil {
		return Entity{}, &ValidationError{Problems: []Problem{{Message: err.Error()}}}
	}
	name, spec, err := c.Normalize(kind, raw)
	if err != nil {
		return Entity{}, err
	}
	return Entity{ID: StableID(workspace, kind, name), Workspace: workspace, Kind: kind, Name: name, Spec: spec}, nil
}

// StableID derives an identifier from a name, for snapshots compiled without a
// database. Compiling the same file twice gives the same identifiers.
func StableID(workspace string, kind Kind, name string) string {
	sum := sha256.Sum256([]byte(refKey(workspace, kind, name)))
	sum[6] = sum[6]&0x0f | 0x80 // UUID version 8: custom content
	sum[8] = sum[8]&0x3f | 0x80 // RFC 9562 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// ValidName tells whether a name is acceptable for an entity or a workspace.
func ValidName(name string) bool {
	if name == "" || len(name) > maxNameLength {
		return false
	}
	for i, r := range name {
		if !isAlphanumeric(r) && (i == 0 || !strings.ContainsRune("._-", r)) {
			return false
		}
	}
	return true
}

func isAlphanumeric(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}
