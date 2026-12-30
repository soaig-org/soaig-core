package openapi_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/openapi"
	"github.com/soaig-org/soaig-core/internal/testplugins"
)

func convert(t *testing.T, document string) *openapi.Result {
	t.Helper()
	result, err := openapi.Convert([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	check(t, result)
	return result
}

// check sends the tools through the validation of the plugin mcp.
func check(t *testing.T, result *openapi.Result) {
	t.Helper()
	if len(result.Tools) == 0 {
		return
	}
	catalog, err := config.NewCatalog(api.Schemas, testplugins.Folders()...)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := json.Marshal(map[string]any{
		"name": "mcp", "plugin": "mcp", "config": map[string]any{"base_path": result.BasePath, "tools": result.Tools}, "service": "s",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := catalog.Normalize(config.KindPlugin, binding); err != nil {
		t.Errorf("the plugin refuses the tools: %v", err)
	}
}

// operation converts a document that has a single operation, and a schema Order.
func operation(t *testing.T, method, path, content string) *openapi.Result {
	t.Helper()
	return convert(t, `
openapi: 3.0.3
paths:
  "`+path+`":
    `+method+`: `+content+`
components:
  schemas:
    Order:
      type: object
      required: [id, quantity]
      properties:
        id: {type: string, readOnly: true}
        quantity: {type: integer, minimum: 0, exclusiveMinimum: true, example: 3}
        note: {type: string, nullable: true, enum: [a, b]}
        parent: {$ref: "#/components/schemas/Order"}
  parameters:
    Page: {name: page, in: query, schema: {type: integer}}
    Loop: {$ref: "#/components/parameters/Loop"}
`)
}

func tool(t *testing.T, method, path, content string) openapi.Tool {
	t.Helper()
	result := operation(t, method, path, content)
	if len(result.Tools) != 1 {
		t.Fatalf("got %+v", result)
	}
	return result.Tools[0]
}

// same compares values as JSON.
func same(t *testing.T, got any, want string) {
	t.Helper()
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if json.Unmarshal(encoded, &a) != nil || json.Unmarshal([]byte(want), &b) != nil || !reflect.DeepEqual(a, b) {
		t.Errorf("got  %s\nwant %s", encoded, want)
	}
}

func TestReadingTool(t *testing.T) {
	got := tool(t, "get", "/orders/{order-id}", `
      operationId: orders.get
      summary: Read an order
      description: With its lines.
      parameters:
      - {name: order-id, in: path, required: true, description: Its number., schema: {type: string}}
      - {name: "filter[status]", in: query, schema: {type: array, items: {type: string}}}
      - {name: X-Tenant, in: header, required: true, schema: {type: string}}
      - {$ref: "#/components/parameters/Page"}
      responses: {200: {description: The order.}}`)
	same(t, got, `{
      "name": "orders_get", "enabled": true, "description": "Read an order\n\nWith its lines.", "method": "GET", "path": "/orders/{order-id}",
      "query": {"filter_status": "filter[status]", "page": "page"}, "headers": {"X-Tenant": "X-Tenant"},
      "input_schema": {
        "type": "object", "additionalProperties": false, "required": ["order-id", "X-Tenant"],
        "properties": {
          "order-id": {"type": "string", "description": "Its number."},
          "filter_status": {"type": "array", "items": {"type": "string"}},
          "X-Tenant": {"type": "string"},
          "page": {"type": "integer"}
        }
      }
    }`)
}

func TestWritingTool(t *testing.T) {
	got := tool(t, "post", "/orders", `
      requestBody:
        required: true
        description: The order.
        content: {application/json; charset=utf-8: {schema: {$ref: "#/components/schemas/Order"}}}`)
	if got.Name != "post_orders" || got.Description != "POST /orders" || got.Enabled || got.Body != "body" {
		t.Errorf("got %+v", got)
	}
	same(t, got.InputSchema, `{
      "type": "object", "additionalProperties": false, "required": ["body"],
      "properties": {"body": {"$ref": "#/$defs/Order", "description": "The order."}},
      "$defs": {"Order": {
        "type": "object", "required": ["quantity"],
        "properties": {
          "quantity": {"type": "integer", "exclusiveMinimum": 0},
          "note": {"type": ["string", "null"], "enum": ["a", "b", null]},
          "parent": {"$ref": "#/$defs/Order"}
        }
      }}
    }`)
}

func TestSchemas(t *testing.T) {
	got := tool(t, "put", "/x", `
      requestBody:
        content:
          application/json:
            schema:
              allOf: [{$ref: "#/components/schemas/Order"}, {type: object, x-internal: 1}]
              additionalProperties: false
              properties: {n: {type: number, maximum: 5, exclusiveMaximum: false}}`)
	same(t, got.InputSchema["properties"], `{"body": {
      "allOf": [{"$ref": "#/$defs/Order"}, {"type": "object"}], "additionalProperties": false,
      "properties": {"n": {"type": "number", "maximum": 5}}
    }}`)
}

func TestBodies(t *testing.T) {
	for content, want := range map[string]string{
		`{"*/*": {}}`: `{"body":{}}`,
		`{application/xml: {schema: {type: string}}}`:                                                       `{}`,
		`{"*/*": {}, "application/*": {}, application/json: {schema: {type: string}}, application/xml: {}}`: `{"body":{"type":"string"}}`,
	} {
		same(t, tool(t, "post", "/x", "{requestBody: {content: "+content+"}}").InputSchema["properties"], want)
	}
}

func TestOptionalParameterWithoutSchema(t *testing.T) {
	result := convert(t, `{"openapi": "3.0.0",
      "paths": {"/x": {"get": {"parameters": [{"name": "q", "in": "query", "schema": {"$ref": "#/components/schemas/Bad"}}]}}},
      "components": {"schemas": {"Bad": {"type": "string", "not": {"$ref": "#/none"}}}}}`)
	same(t, result.Tools[0].InputSchema, `{"type": "object", "properties": {}, "additionalProperties": false}`)
}

func TestDates(t *testing.T) {
	got := tool(t, "get", "/x", "{parameters: [{name: day, in: query, schema: {type: string, default: 2026-01-31}}]}")
	same(t, got.InputSchema["properties"], `{"day": {"type": "string", "default": "2026-01-31"}}`)
}

func TestListsInOneValue(t *testing.T) {
	list := "schema: {type: [array, 'null'], items: {type: string}}"
	got := tool(t, "get", "/x/{ids}", `
      parameters:
      - {name: ids, in: path, required: true, description: Numbers., `+list+`}
      - {name: tags, in: query, explode: false, `+list+`}`)
	same(t, got.InputSchema["properties"], `{
      "ids": {"type": "string", "description": "Numbers. Values separated by commas."},
      "tags": {"type": "string", "description": "Values separated by commas."}
    }`)
}

func TestParameters(t *testing.T) {
	// The operation works without the parameters that tools cannot send.
	got := tool(t, "get", "/{undeclared}/x", `
      parameters:
      - {name: session, in: cookie, schema: {type: string}}
      - {name: filter, in: query, schema: {type: object}}
      - {name: filters, in: query, schema: {type: array, items: {type: object}}}
      - {name: piped, in: query, style: pipeDelimited, schema: {type: array, items: {type: string}}}
      - {name: matrix, in: header, style: other, schema: {type: array, items: {type: string}}}
      - {name: json, in: query, content: {application/json: {}}}
      - {name: Authorization, in: header, required: true, schema: {type: string}}
      - {name: Host, in: header, schema: {type: string}}
      - {name: undeclared, in: query, schema: {type: string}}
      - {name: "[]", in: query, schema: {type: string}}
      - {$ref: "#/components/parameters/Loop"}`)
	same(t, got.InputSchema["properties"], `{"undeclared": {"type": "string"}, "undeclared_2": {"type": "string"}, "argument": {"type": "string"}}`)
	same(t, got.Query, `{"undeclared_2": "undeclared", "argument": "[]"}`)
	same(t, got.InputSchema["required"], `["undeclared"]`)

	result := convert(t, `{"openapi": "3.1.0", "paths": {"/x": {
      "parameters": [{"name": "a", "in": "query", "schema": {"type": "string"}}],
      "get": {"parameters": [{"name": "a", "in": "query", "schema": {"type": "integer"}}]}
    }}}`)
	same(t, result.Tools[0].InputSchema["properties"], `{"a": {"type": "integer"}}`)
}

func TestSkippedOperations(t *testing.T) {
	huge := strings.Repeat("x", 70000)
	many := strings.Repeat("{type: string}, ", 1000)
	for content, reason := range map[string]string{
		`{parameters: [{name: f, in: query, required: true, schema: {type: object}}]}`:             `the parameter "f" has a format`,
		`{parameters: [{name: c, in: cookie, required: true, schema: {type: string}}]}`:            `the parameter "c" cannot be sent`,
		`{parameters: [{name: id, in: path, required: true, schema: {type: object}}]}`:             `the parameter "id" has a format`,
		`{requestBody: {required: true, content: {multipart/form-data: {}}}}`:                      "its body is not JSON",
		`{requestBody: {content: {application/json: {schema: {$ref: other.json}}}}}`:               "it uses other.json",
		`{requestBody: {content: {application/json: {schema: {items: {$ref: "#/no~1ne"}}}}}}`:      "it uses #/no~1ne",
		`{requestBody: {content: {application/json: {schema: {anyOf: [{$ref: "#/none"}]}}}}}`:      "it uses #/none",
		`{requestBody: {content: {application/json: {schema: {properties: {a: {$ref: "#/n"}}}}}}}`: "it uses #/n",
		`{requestBody: {content: {application/json: {schema: {title: ` + huge + `}}}}}`:            "too large",
		`{requestBody: {content: {application/json: {schema: {anyOf: [` + many + `]}}}}}`:          "too large",
		`{parameters: [{name: q, in: query, required: true, schema: {not: {$ref: "#/none"}}}]}`:    "it uses #/none",
	} {
		result := operation(t, "post", "/x/{id}", content)
		if len(result.Skipped) != 1 || !strings.Contains(result.Skipped[0].Reason, reason) {
			t.Errorf("%.80s: got %+v", content, result)
		}
	}
	if result := operation(t, "get", "/a b", "{}"); len(result.Skipped) != 1 || result.Skipped[0].Method != "GET" {
		t.Errorf("got %+v", result)
	}
}

func TestNamesAndDescriptions(t *testing.T) {
	long := strings.Repeat("é", 2000)
	var paths strings.Builder
	for i := range 3 {
		fmt.Fprintf(&paths, "  /p%d:\n    get: {operationId: %s, summary: %s, deprecated: true}\n", i, strings.Repeat("n", 80), long)
	}
	tools := convert(t, "openapi: 3.0.0\npaths:\n"+paths.String()).Tools
	if name := tools[2].Name; len(name) != 64 || !strings.HasSuffix(name, "n_3") {
		t.Errorf("got %s", name)
	}
	if got := []rune(tools[0].Description); len(got) != 1024 || tools[0].Enabled {
		t.Errorf("got %d characters, enabled: %v", len(got), tools[0].Enabled)
	}
	if got := tool(t, "get", "/x", "{summary: Read, description: Read it.}").Description; got != "Read it." {
		t.Errorf("got %q", got)
	}
}

func TestTooManyOperations(t *testing.T) {
	var paths strings.Builder
	for i := range 501 {
		fmt.Fprintf(&paths, "  /p%d: {get: {}}\n", i)
	}
	if result := convert(t, "openapi: 3.0.0\npaths:\n"+paths.String()); len(result.Tools) != 500 || len(result.Skipped) != 1 {
		t.Errorf("got %d tools, %d skipped", len(result.Tools), len(result.Skipped))
	}
}

func TestBasePath(t *testing.T) {
	for servers, want := range map[string]string{
		`[]`:                                 "/",
		`[{url: "https://api.example.com"}]`: "/",
		`[{url: "https://api.example.com/v1/"}, {url: /other}]`:        "/v1",
		`[{url: "/{version}", variables: {version: {default: v2}}}]`:   "/v2",
		`[{url: "https://{host}/x", variables: {host: {default: a}}}]`: "/x",
		`[{url: "http://[bad"}]`:                                       "/",
	} {
		if got := convert(t, "openapi: 3.1.0\nservers: "+servers).BasePath; got != want {
			t.Errorf("%s: got %s, want %s", servers, got, want)
		}
	}
}

func TestOtherDocuments(t *testing.T) {
	for document, message := range map[string]string{
		"swagger: '2.0'": "convert it to OpenAPI 3", "a: 1": "not an OpenAPI 3 document", "": "not an OpenAPI 3 document",
		"[": "invalid YAML", "a: .nan": "invalid YAML",
	} {
		if _, err := openapi.Convert([]byte(document)); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%q: got %v, want %q", document, err, message)
		}
	}
}

// The Admin API is a document that nobody wrote for this package.
func TestAdminAPI(t *testing.T) {
	result := convert(t, string(api.OpenAPI))
	names := map[string]openapi.Tool{}
	for _, tool := range result.Tools {
		names[tool.Name] = tool
	}
	if got := names["getService"]; !got.Enabled || got.Path != "/v1/workspaces/{workspace}/services/{name}" {
		t.Errorf("got %+v", got)
	}
	for _, skipped := range result.Skipped {
		upload := skipped.Path == "/v1/installed-plugins"
		if !upload && !strings.Contains(skipped.Reason, "not in the document") {
			t.Errorf("got %+v", skipped)
		}
	}
}
