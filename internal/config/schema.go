package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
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
}

// loadSchema compiles a JSON Schema, and returns its source with it.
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
	compiler.RegisterFormat(&jsonschema.Format{Name: "bounded-regex", Validate: validateRegex})
	compiler.RegisterFormat(&jsonschema.Format{Name: "country", Validate: validateCountry})
	compiler.RegisterFormat(&jsonschema.Format{Name: "jq", Validate: jq.Validate})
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
