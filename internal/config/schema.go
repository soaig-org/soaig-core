package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/soaig-org/soaig-core/internal/jq"
	"github.com/soaig-org/soaig-core/internal/pattern"
)

var printer = message.NewPrinter(language.English)

type schema struct {
	compiled *jsonschema.Schema
	document map[string]any
	// filters checks the texts of the format jq.
	filters *jq.Program
}

// loadSchema compiles a JSON Schema, and returns its source with it.
func loadSchema(files fs.FS, name string) (schema, json.RawMessage, error) {
	content, err := fs.ReadFile(files, name)
	if err != nil {
		return schema{}, nil, err
	}
	s, err := parseSchema(name, content, nil)
	return s, content, err
}

// parseSchema compiles a schema. filters may be nil when nothing has the format jq.
func parseSchema(name string, content []byte, filters *jq.Program) (schema, error) {
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
	if err != nil {
		return schema{}, fmt.Errorf("%s: %w", name, err)
	}
	object, ok := document.(map[string]any)
	if !ok {
		return schema{}, fmt.Errorf("%s: not a JSON object", name)
	}
	compiled, err := compileSchema(name, object, filters)
	return schema{compiled: compiled, document: object, filters: filters}, err
}

func compileSchema(name string, document map[string]any, filters *jq.Program) (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	compiler.RegisterFormat(&jsonschema.Format{Name: "cidr", Validate: validateCIDR})
	compiler.RegisterFormat(&jsonschema.Format{Name: "bounded-regex", Validate: validateRegex})
	compiler.RegisterFormat(&jsonschema.Format{Name: "country", Validate: validateCountry})
	compiler.RegisterFormat(&jsonschema.Format{Name: "jq", Validate: filters.Validate})
	location := "soaig:///" + name
	if err := compiler.AddResource(location, document); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	compiled, err := compiler.Compile(location)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return compiled, nil
}

// scopesKeyword marks, in the schema of a plugin, a field that only exists in some
// scopes. In the others, it is unknown and never required.
const scopesKeyword = "x-soaig-scopes"

// byScope returns the schema for each scope, or nil when they are all the same.
func (s schema) byScope(name string, scopes []string) (map[string]schema, error) {
	properties, _ := s.document["properties"].(map[string]any)
	limits := map[string][]any{}
	for field, property := range properties {
		if document, ok := property.(map[string]any); ok && document[scopesKeyword] != nil {
			limits[field], _ = document[scopesKeyword].([]any)
		}
	}
	if len(limits) == 0 {
		return nil, nil
	}
	schemas := map[string]schema{}
	for _, scope := range scopes {
		absent := func(field any) bool {
			limit, limited := limits[fmt.Sprint(field)]
			return limited && !slices.Contains(limit, any(scope))
		}
		document := maps.Clone(s.document)
		kept := maps.Clone(properties)
		maps.DeleteFunc(kept, func(field string, _ any) bool { return absent(field) })
		document["properties"] = kept
		if required, ok := s.document["required"].([]any); ok {
			document["required"] = slices.DeleteFunc(slices.Clone(required), absent)
		}
		compiled, err := compileSchema(name, document, s.filters)
		if err != nil {
			return nil, err
		}
		schemas[scope] = schema{compiled: compiled, document: document}
	}
	return schemas, nil
}

// validateRegex accepts an expression that is cheap enough to run on any request.
func validateRegex(value any) error {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	_, err := pattern.Compile(text)
	return err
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

// unknownCountry stands for the addresses whose country is not known.
const unknownCountry = "XX"

// validateCountry accepts the two letters of a country. A mistake such as UK, which
// is GB, would otherwise never match an address.
func validateCountry(value any) error {
	text, ok := value.(string)
	if !ok || text == unknownCountry {
		return nil
	}
	region, err := language.ParseRegion(text)
	if err != nil || !region.IsCountry() {
		return errors.New("two letters are expected, such as FR")
	}
	if code := region.Canonicalize().String(); code != text {
		return fmt.Errorf("the code of this country is %s", code)
	}
	return nil
}

// applyDefaults fills in missing properties, at every level that is present.
func applyDefaults(schema map[string]any, value any) {
	switch value := value.(type) {
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		for name, raw := range properties {
			property, _ := raw.(map[string]any)
			if current, present := value[name]; present {
				applyDefaults(property, current)
			} else if fallback, ok := property["default"]; ok {
				value[name] = clone(fallback)
			}
		}
	case []any:
		if items, ok := schema["items"].(map[string]any); ok {
			for _, item := range value {
				applyDefaults(items, item)
			}
		}
	}
}

// dropUnknownDefaults removes the properties that the schema next refuses, when they hold
// the default of the schema previous, at every level that both describe.
func dropUnknownDefaults(previous, next map[string]any, value any) {
	switch value := value.(type) {
	case map[string]any:
		before, _ := previous["properties"].(map[string]any)
		after, _ := next["properties"].(map[string]any)
		for name, raw := range before {
			current, present := value[name]
			if !present {
				continue
			}
			property, _ := raw.(map[string]any)
			if kept, ok := after[name]; ok {
				kept, _ := kept.(map[string]any)
				dropUnknownDefaults(property, kept, current)
			} else if next["additionalProperties"] == false && isDefault(property, current) {
				delete(value, name)
			}
		}
	case []any:
		before, _ := previous["items"].(map[string]any)
		after, _ := next["items"].(map[string]any)
		for _, item := range value {
			dropUnknownDefaults(before, after, item)
		}
	}
}

// isDefault tells whether a value is the default of its schema. Each time that a document
// is normalized, applyDefaults may fill in one more level of it.
func isDefault(schema map[string]any, value any) bool {
	fallback, ok := schema["default"]
	if !ok {
		return false
	}
	filled := clone(fallback)
	for {
		if reflect.DeepEqual(filled, value) {
			return true
		}
		before := clone(filled)
		applyDefaults(schema, filled)
		if reflect.DeepEqual(filled, before) {
			return false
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

// validate lists the problems of a document. prefix is its place in the entity.
func (s schema) validate(entity, prefix string, value any) []Problem {
	err := s.compiled.Validate(value)
	var invalid *jsonschema.ValidationError
	if !errors.As(err, &invalid) {
		return nil
	}
	return explain(invalid, func(location []string, message string) Problem {
		if prefix != "" {
			location = append([]string{prefix}, location...)
		}
		return Problem{Entity: entity, Path: strings.Join(location, "."), Message: message}
	})
}

// explain keeps the causes that a person can act on: the leaves of the error, and
// clearer words for the errors that the library reports badly.
func explain(e *jsonschema.ValidationError, problem func(location []string, message string) Problem) []Problem {
	switch reason := e.ErrorKind.(type) {
	case *kind.PropertyNames:
		// The library reports another location.
		return []Problem{problem(nil, fmt.Sprintf("the name %q is not allowed here", reason.Property))}
	case *kind.Not:
		return []Problem{problem(e.InstanceLocation, "this value is not allowed here")}
	}
	if len(e.Causes) == 0 {
		return []Problem{problem(e.InstanceLocation, e.ErrorKind.LocalizedString(printer))}
	}
	var problems []Problem
	for _, cause := range e.Causes {
		problems = append(problems, explain(cause, problem)...)
	}
	return problems
}
