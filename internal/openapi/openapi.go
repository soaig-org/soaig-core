// Package openapi turns the description of an API, in OpenAPI 3, into the tools
// of the mcp plugin. Its output is only a proposal: a person reviews it before it
// becomes a configuration.
package openapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/soaig-org/soaig-core/internal/config"
)

// maxTools is the limit in the schema of the mcp plugin.
const maxTools = 500

// Tool is an element of "tools" in the configuration of the mcp plugin.
type Tool struct {
	Name        string            `json:"name" yaml:"name"`
	Enabled     bool              `json:"enabled" yaml:"enabled"`
	Description string            `json:"description" yaml:"description"`
	Method      string            `json:"method" yaml:"method"`
	Path        string            `json:"path" yaml:"path"`
	Query       map[string]string `json:"query,omitempty" yaml:"query,omitempty"`
	Headers     map[string]string `json:"headers,omitempty" yaml:"headers,omitempty"`
	Body        string            `json:"body,omitempty" yaml:"body,omitempty"`
	InputSchema map[string]any    `json:"input_schema" yaml:"input_schema"`
}

// Skipped is an operation that cannot be a tool.
type Skipped struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Result is what an API offers to agents.
type Result struct {
	// BasePath is the path of the first server of the document.
	BasePath string    `json:"base_path"`
	Tools    []Tool    `json:"tools"`
	Skipped  []Skipped `json:"skipped"`
}

// document is an OpenAPI document, decoded without any type.
type document map[string]any

// methods are the ones that become tools, in the order of the result.
var methods = []string{"get", "post", "put", "patch", "delete"}

// Convert reads a document, in YAML or JSON. The tools that only read are
// enabled, the others wait for a decision. The error is a
// *config.ValidationError.
func Convert(content []byte) (*Result, error) {
	d, err := parse(content)
	if err != nil {
		return nil, &config.ValidationError{Problems: []config.Problem{{Message: err.Error()}}}
	}
	result := &Result{BasePath: d.basePath(), Tools: []Tool{}, Skipped: []Skipped{}}
	names := map[string]bool{}
	paths := object(d["paths"])
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		item := d.resolve(paths[path])
		for _, method := range methods {
			operation := object(item[method])
			if operation == nil {
				continue
			}
			tool, err := d.tool(method, path, item, operation)
			if err == nil && len(result.Tools) == maxTools {
				err = fmt.Errorf("a server offers %d tools at most", maxTools)
			}
			if err != nil {
				result.Skipped = append(result.Skipped, Skipped{Method: strings.ToUpper(method), Path: path, Reason: err.Error()})
				continue
			}
			tool.Name = unique(tool.Name, names)
			result.Tools = append(result.Tools, tool)
		}
	}
	return result, nil
}

func parse(content []byte) (document, error) {
	var d document
	// YAML does not read every JSON document: it refuses some escapes.
	if json.Unmarshal(content, &d) != nil {
		if err := parseYAML(content, &d); err != nil {
			return nil, fmt.Errorf("invalid YAML: %w", err)
		}
	}
	if version, _ := d["openapi"].(string); strings.HasPrefix(version, "3.") {
		return d, nil
	}
	if _, old := d["swagger"]; old {
		return nil, fmt.Errorf("this is a Swagger 2 document: convert it to OpenAPI 3 first")
	}
	return nil, fmt.Errorf("this is not an OpenAPI 3 document")
}

// parseYAML gives a document the types that it would have in JSON.
func parseYAML(content []byte, d *document) error {
	var decoded any
	if err := yaml.Unmarshal(content, &decoded); err != nil {
		return err
	}
	encoded, err := json.Marshal(textKeys(decoded))
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, d)
}

// textKeys turns the keys into text: the status 200 is a number in YAML.
func textKeys(value any) any {
	switch value := value.(type) {
	case map[any]any:
		converted := make(map[string]any, len(value))
		for key, item := range value {
			converted[fmt.Sprint(key)] = textKeys(item)
		}
		return converted
	case map[string]any:
		for key, item := range value {
			value[key] = textKeys(item)
		}
	case []any:
		for i, item := range value {
			value[i] = textKeys(item)
		}
	}
	return value
}

// basePath returns the path of the first server, with its default variables.
func (d document) basePath() string {
	servers, _ := d["servers"].([]any)
	if len(servers) == 0 {
		return "/"
	}
	server := object(servers[0])
	address, _ := server["url"].(string)
	for name, variable := range object(server["variables"]) {
		address = strings.ReplaceAll(address, "{"+name+"}", fmt.Sprint(object(variable)["default"]))
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return "/"
	}
	return "/" + strings.Trim(parsed.EscapedPath(), "/")
}

// object returns nil for anything else than an object.
func object(value any) map[string]any {
	o, _ := value.(map[string]any)
	return o
}

func text(value any) string {
	s, _ := value.(string)
	return strings.TrimSpace(s)
}

// maxReferences stops the references that go around in circles.
const maxReferences = 20

// resolve follows the references of an object, inside the document only.
func (d document) resolve(value any) map[string]any {
	current := object(value)
	for range maxReferences {
		reference, ok := current["$ref"].(string)
		if !ok {
			return current
		}
		current = object(d.find(reference))
	}
	return nil
}

var unescapePointer = strings.NewReplacer("~1", "/", "~0", "~")

// find returns the target of a reference such as "#/components/schemas/Order", or
// nil.
func (d document) find(reference string) any {
	pointer, local := strings.CutPrefix(reference, "#/")
	if !local {
		return nil
	}
	var current any = map[string]any(d)
	for part := range strings.SplitSeq(pointer, "/") {
		if decoded, err := url.PathUnescape(part); err == nil {
			part = decoded
		}
		current = object(current)[unescapePointer.Replace(part)]
	}
	return current
}

// maxName is the longest name that every large model provider accepts.
const maxName = 64

var (
	notInTool     = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
	notInArgument = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)
)

// clean replaces the characters that a name cannot hold.
func clean(name string, forbidden *regexp.Regexp) string {
	name = strings.Trim(forbidden.ReplaceAllString(name, "_"), "_")
	return name[:min(len(name), maxName)]
}

// unique adds a number to a name that is already taken, and takes it.
func unique(name string, taken map[string]bool) string {
	candidate := name
	for i := 2; taken[candidate]; i++ {
		suffix := "_" + strconv.Itoa(i)
		candidate = name[:min(len(name), maxName-len(suffix))] + suffix
	}
	taken[candidate] = true
	return candidate
}
