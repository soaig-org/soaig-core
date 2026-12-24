package openapi

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Limits of the description of the arguments of one tool. Models read it at each
// conversation, and a small document can describe a huge one.
const (
	maxSchemas     = 1000
	maxSchemaBytes = 64 << 10
)

var errTooLarge = errors.New("the description of its arguments is too large")

// converter turns the schemas of a document into one that stands alone, in JSON
// Schema 2020-12. Shared schemas become definitions, so that they can refer to
// themselves.
type converter struct {
	document
	names       map[string]string // of the definitions, by reference
	taken       map[string]bool
	definitions map[string]any
	count       int
}

// Keywords by what they hold. The others are copied.
var (
	oneSchema = []string{
		"additionalProperties", "contains", "else", "if", "items", "not", "propertyNames", "then", "unevaluatedItems", "unevaluatedProperties",
	}
	listOfSchemas = []string{"allOf", "anyOf", "oneOf", "prefixItems"}
	mapOfSchemas  = []string{"dependentSchemas", "patternProperties", "properties"}
	// What models do not need, or what only OpenAPI understands.
	ignored = []string{
		"$anchor", "$comment", "$defs", "$id", "$ref", "$schema", "deprecated", "discriminator", "example", "examples",
		"externalDocs", "nullable", "readOnly", "writeOnly", "xml",
	}
)

func (c *converter) convert(source any) (any, error) {
	c.count++
	if c.count > maxSchemas {
		return nil, errTooLarge
	}
	schema, ok := source.(map[string]any)
	if !ok {
		return source, nil // true or false
	}
	converted := map[string]any{}
	if reference, ok := schema["$ref"].(string); ok {
		name, err := c.define(reference)
		if err != nil {
			return nil, err
		}
		converted["$ref"] = "#/$defs/" + name
	}
	for keyword, value := range schema {
		if slices.Contains(ignored, keyword) || strings.HasPrefix(keyword, "x-") {
			continue
		}
		value, err := c.keyword(keyword, value)
		if err != nil {
			return nil, err
		}
		converted[keyword] = value
	}
	modernize(schema, converted)
	c.dropReadOnly(schema, converted)
	return converted, nil
}

func (c *converter) keyword(keyword string, value any) (any, error) {
	switch {
	case slices.Contains(oneSchema, keyword):
		return c.convert(value)
	case slices.Contains(listOfSchemas, keyword):
		list, _ := value.([]any)
		converted := make([]any, len(list))
		for i, item := range list {
			var err error
			if converted[i], err = c.convert(item); err != nil {
				return nil, err
			}
		}
		return converted, nil
	case slices.Contains(mapOfSchemas, keyword):
		converted := map[string]any{}
		for name, item := range object(value) {
			var err error
			if converted[name], err = c.convert(item); err != nil {
				return nil, err
			}
		}
		return converted, nil
	default:
		return value, nil
	}
}

// define returns the name of the definition that a reference points to.
func (c *converter) define(reference string) (string, error) {
	if name, known := c.names[reference]; known {
		return name, nil
	}
	target := c.find(reference)
	if target == nil {
		return "", fmt.Errorf("it uses %s, which is not in the document", reference)
	}
	name := clean(reference[strings.LastIndex(reference, "/")+1:], notInArgument)
	name = unique(name, c.taken)
	c.names[reference] = name // before the conversion, which may come back here
	converted, err := c.convert(target)
	if err != nil {
		// The tool may do without the parameter that needed it.
		delete(c.names, reference)
		delete(c.definitions, name)
		return "", err
	}
	c.definitions[name] = converted
	return name, nil
}

// modernize replaces the keywords of OpenAPI 3.0 that JSON Schema has dropped.
func modernize(source, converted map[string]any) {
	for exclusive, bound := range map[string]string{"exclusiveMinimum": "minimum", "exclusiveMaximum": "maximum"} {
		strict, old := source[exclusive].(bool)
		if !old {
			continue
		}
		delete(converted, exclusive)
		if limit, found := source[bound]; strict && found {
			converted[exclusive] = limit
			delete(converted, bound)
		}
	}
	if name, simple := source["type"].(string); simple && source["nullable"] == true {
		converted["type"] = []any{name, "null"}
		if values, ok := source["enum"].([]any); ok && !slices.Contains(values, nil) {
			converted["enum"] = append(slices.Clone(values), nil)
		}
	}
}

// dropReadOnly removes the properties that only the API writes.
func (c *converter) dropReadOnly(source, converted map[string]any) {
	hidden := map[string]bool{}
	for name, property := range object(source["properties"]) {
		if c.resolve(property)["readOnly"] == true {
			hidden[name] = true
			delete(object(converted["properties"]), name)
		}
	}
	required, ok := source["required"].([]any)
	if !ok || len(hidden) == 0 {
		return
	}
	converted["required"] = slices.DeleteFunc(slices.Clone(required), func(name any) bool { return hidden[text(name)] })
}
