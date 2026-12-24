package openapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// maxDescription is the longest description that every large model provider
// accepts, in characters.
const maxDescription = 1024

var (
	placeholder = regexp.MustCompile(`\{([^{}]*)\}`)
	// The characters that the mcp plugin accepts, once the placeholders are gone.
	plainPath  = regexp.MustCompile(`^/[^\s?#{}]*$`)
	headerName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

// reservedHeaders belong to the connection, to the credentials of the client or
// to the gateway. OpenAPI ignores the first three as parameters.
var reservedHeaders = []string{
	"accept", "content-type", "authorization", "accept-encoding", "connection", "content-length", "cookie", "expect", "host",
	"te", "trailer", "transfer-encoding", "upgrade",
}

// builder collects the arguments of one tool.
type builder struct {
	document
	tool       Tool
	schemas    *converter
	names      map[string]bool
	properties map[string]any
	required   []string
}

// tool converts an operation. The error says why it cannot be a tool.
func (d document) tool(method, path string, item, operation map[string]any) (Tool, error) {
	deprecated, _ := operation["deprecated"].(bool)
	b := &builder{
		document: d,
		tool: Tool{
			Name:        toolName(method, path, text(operation["operationId"])),
			Enabled:     method == "get" && !deprecated,
			Description: describe(method, path, operation),
			Method:      strings.ToUpper(method),
			Query:       map[string]string{},
			Headers:     map[string]string{},
		},
		schemas:    &converter{document: d, names: map[string]string{}, taken: map[string]bool{}, definitions: map[string]any{}},
		names:      map[string]bool{},
		properties: map[string]any{},
	}
	parameters := d.parameters(item, operation)
	if err := b.setPath(path, parameters); err != nil {
		return Tool{}, err
	}
	for _, parameter := range parameters {
		if err := b.addParameter(parameter); err != nil {
			return Tool{}, err
		}
	}
	if err := b.addBody(d.resolve(operation["requestBody"])); err != nil {
		return Tool{}, err
	}
	b.tool.InputSchema = b.inputSchema()
	if encoded, err := json.Marshal(b.tool.InputSchema); err != nil || len(encoded) > maxSchemaBytes {
		return Tool{}, errTooLarge
	}
	return b.tool, nil
}

func toolName(method, path, operationID string) string {
	if name := clean(operationID, notInTool); name != "" {
		return name
	}
	return clean(method+path, notInTool)
}

// describe returns what the document says about the operation.
func describe(method, path string, operation map[string]any) string {
	summary, details := text(operation["summary"]), text(operation["description"])
	description := summary
	if summary == "" || strings.HasPrefix(details, summary) {
		description = details
	} else if details != "" {
		description = summary + "\n\n" + details
	}
	if description == "" {
		return strings.ToUpper(method) + " " + path
	}
	if characters := []rune(description); len(characters) > maxDescription {
		return string(characters[:maxDescription-1]) + "…"
	}
	return description
}

// parameters returns the ones of the path and of the operation, which win.
func (d document) parameters(item, operation map[string]any) []map[string]any {
	var merged []map[string]any
	positions := map[string]int{}
	for _, owner := range []map[string]any{item, operation} {
		list, _ := owner["parameters"].([]any)
		for _, raw := range list {
			parameter := d.resolve(raw)
			key := text(parameter["in"]) + " " + text(parameter["name"])
			if position, found := positions[key]; found {
				merged[position] = parameter
				continue
			}
			positions[key] = len(merged)
			merged = append(merged, parameter)
		}
	}
	return merged
}

// setPath turns the parameters of the path into arguments.
func (b *builder) setPath(path string, parameters []map[string]any) error {
	var failure error
	b.tool.Path = placeholder.ReplaceAllStringFunc(path, func(match string) string {
		name := match[1 : len(match)-1]
		parameter := map[string]any{"name": name, "schema": map[string]any{"type": "string"}}
		for _, candidate := range parameters {
			if candidate["in"] == "path" && candidate["name"] == name {
				parameter = candidate
			}
		}
		schema, err := b.schemaOf(parameter)
		if err != nil {
			failure = err
		}
		return "{" + b.addArgument(name, schema, true) + "}"
	})
	if failure == nil && !plainPath.MatchString(placeholder.ReplaceAllString(path, "")) {
		failure = errors.New("its path is not one that the gateway can send")
	}
	return failure
}

// addParameter adds a parameter of the query or a header.
func (b *builder) addParameter(parameter map[string]any) error {
	name, place := text(parameter["name"]), text(parameter["in"])
	if place == "path" || place == "header" && slices.Contains(reservedHeaders[:3], strings.ToLower(name)) {
		return nil
	}
	required, _ := parameter["required"].(bool)
	schema, err := b.schemaOf(parameter)
	if err == nil && !sendable(place, name) {
		err = fmt.Errorf("the parameter %q cannot be sent", name)
	}
	if err != nil {
		if required {
			return err
		}
		return nil // the operation works without it
	}
	argument := b.addArgument(name, schema, required)
	if place == "query" {
		b.tool.Query[argument] = name
	} else {
		b.tool.Headers[argument] = name
	}
	return nil
}

func sendable(place, name string) bool {
	switch place {
	case "query":
		return name != ""
	case "header":
		return headerName.MatchString(name) && !slices.Contains(reservedHeaders, strings.ToLower(name))
	default:
		return false
	}
}

// schemaOf returns the schema of the argument that stands for a parameter.
func (b *builder) schemaOf(parameter map[string]any) (map[string]any, error) {
	unsupported := fmt.Errorf("the parameter %q has a format that tools cannot send", text(parameter["name"]))
	source := b.resolve(parameter["schema"])
	if source == nil || isObject(source) {
		return nil, unsupported
	}
	description := text(parameter["description"])
	if hasType(source, "array") {
		if isObject(b.resolve(source["items"])) {
			return nil, unsupported
		}
		switch listFormat(parameter) {
		case "repeated":
		case "commas":
			return map[string]any{"type": "string", "description": strings.TrimSpace(description + " Values separated by commas.")}, nil
		default:
			return nil, unsupported
		}
	}
	converted, err := b.schemas.convert(parameter["schema"])
	if err != nil {
		return nil, err
	}
	schema := object(converted)
	if description != "" {
		schema["description"] = description
	}
	return schema, nil
}

// listFormat tells how a parameter holds a list, or returns "" for a format that
// the gateway does not know.
func listFormat(parameter map[string]any) string {
	style := text(parameter["style"])
	if parameter["in"] != "query" {
		if style == "" || style == "simple" {
			return "commas"
		}
		return ""
	}
	if style != "" && style != "form" {
		return ""
	}
	if explode, set := parameter["explode"].(bool); set && !explode {
		return "commas"
	}
	return "repeated"
}

func hasType(schema map[string]any, name string) bool {
	if types, several := schema["type"].([]any); several {
		return slices.Contains(types, any(name))
	}
	return schema["type"] == name
}

func isObject(schema map[string]any) bool {
	return hasType(schema, "object") || schema["properties"] != nil
}

// addArgument returns the name that the argument received.
func (b *builder) addArgument(name string, schema map[string]any, required bool) string {
	argument := clean(name, notInArgument)
	if argument == "" {
		argument = "argument"
	}
	argument = unique(argument, b.names)
	b.properties[argument] = schema
	if required {
		b.required = append(b.required, argument)
	}
	return argument
}

func (b *builder) addBody(body map[string]any) error {
	if body == nil {
		return nil
	}
	required, _ := body["required"].(bool)
	source, found := jsonContent(object(body["content"]))
	if !found {
		if required {
			return errors.New("its body is not JSON")
		}
		return nil
	}
	converted, err := b.schemas.convert(source)
	if err != nil {
		return err
	}
	schema, ok := converted.(map[string]any)
	if !ok {
		schema = map[string]any{}
	}
	if description := text(body["description"]); description != "" {
		schema["description"] = description
	}
	b.tool.Body = b.addArgument("body", schema, required)
	return nil
}

// jsonContent returns the schema of a JSON body, if there is one. The most precise type
// wins.
func jsonContent(content map[string]any) (any, bool) {
	names := slices.Sorted(maps.Keys(content))
	for _, wanted := range []string{"application/json", "application/*", "*/*"} {
		i := slices.IndexFunc(names, func(name string) bool {
			name, _, _ = strings.Cut(name, ";")
			return strings.TrimSpace(name) == wanted
		})
		if i < 0 {
			continue
		}
		if schema, found := object(content[names[i]])["schema"]; found {
			return schema, true
		}
		return true, true
	}
	return nil, false
}

func (b *builder) inputSchema() map[string]any {
	schema := map[string]any{"type": "object", "properties": b.properties, "additionalProperties": false}
	if len(b.required) > 0 {
		schema["required"] = b.required
	}
	if len(b.schemas.definitions) > 0 {
		schema["$defs"] = b.schemas.definitions
	}
	return schema
}
