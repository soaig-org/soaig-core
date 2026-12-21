package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// FileFormat identifies declarative files.
const FileFormat = "soaig/v1"

// Declaration is the content of a declarative file: the wanted state of a
// workspace. A kind that is absent from the file is left alone. A kind that is
// present is complete: what the file does not list must not exist.
type Declaration struct {
	Workspace string
	Entities  map[Kind][]Entity
}

// ParseFile reads a YAML or JSON declarative file.
func (c *Catalog) ParseFile(content []byte) (*Declaration, error) {
	var document map[string]any
	if err := yaml.NewDecoder(bytes.NewReader(content)).Decode(&document); err != nil {
		return nil, &ValidationError{Problems: []Problem{{Message: "invalid YAML: " + err.Error()}}}
	}

	var problems []Problem
	if document["format"] != FileFormat {
		problems = append(problems, Problem{Path: "format", Message: fmt.Sprintf("must be %q", FileFormat)})
	}
	d := &Declaration{Workspace: DefaultWorkspace, Entities: map[Kind][]Entity{}}
	if workspace, ok := document["workspace"]; ok {
		name, _ := workspace.(string)
		if !ValidName(name) {
			problems = append(problems, Problem{Path: "workspace", Message: "is not a valid name"})
		}
		d.Workspace = name
	}

	for _, key := range sortedKeys(document) {
		if key == "format" || key == "workspace" {
			continue
		}
		kind, ok := KindFromPlural(key)
		if !ok {
			problems = append(problems, Problem{Path: key, Message: "unknown section"})
			continue
		}
		items, ok := document[key].([]any)
		if !ok && document[key] != nil {
			problems = append(problems, Problem{Path: key, Message: "a list is expected"})
			continue
		}
		d.Entities[kind] = []Entity{}
		for i, item := range items {
			entity, err := c.parseItem(d.Workspace, kind, item)
			var invalid *ValidationError
			if errors.As(err, &invalid) {
				for _, p := range invalid.Problems {
					if p.Entity == "" || p.Entity == string(kind) {
						p.Entity = fmt.Sprintf("%s[%d]", key, i)
					}
					problems = append(problems, p)
				}
				continue
			} else if err != nil {
				return nil, err
			}
			d.Entities[kind] = append(d.Entities[kind], entity)
		}
	}
	if len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}
	return d, nil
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
	sum[6] = sum[6]&0x0f | 0x80
	sum[8] = sum[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// ValidName tells whether a name is acceptable for an entity or a workspace.
func ValidName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for i, r := range name {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !letter && (i == 0 || !strings.ContainsRune("._-", r)) {
			return false
		}
	}
	return true
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
