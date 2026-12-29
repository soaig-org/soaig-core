//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
)

const validated = `
services: [{name: api, host: echo, port: 8080}]
routes:
  - {name: orders, service: api, hosts: [HOST], paths: [/shop]}
  - {name: watched, service: api, hosts: [HOST], paths: [/watched]}
plugins:
  - name: orders
    plugin: request-validator
    route: orders
    config: &strict
      mode: block
      base_path: /shop
      on_unknown_query: refuse
      document: &document
        openapi: 3.1.0
        info: {title: Orders, version: 2026-12-28}
        paths:
          /orders:
            get:
              parameters: [{name: limit, in: query, schema: {type: integer, maximum: 100}}]
              responses: {"200": {description: The orders.}}
            post:
              requestBody:
                required: true
                content: {application/json: {schema: {$ref: "#/components/schemas/Order"}}}
              responses: {"201": {description: The order.}}
          /orders/{id}:
            get:
              parameters: [{name: id, in: path, required: true, schema: {type: integer}}]
        components:
          schemas:
            Order:
              type: object
              required: [items]
              additionalProperties: false
              properties:
                items: {type: array, minItems: 1, items: {type: integer}}
                note: {type: [string, "null"]}
  - {name: watched, plugin: request-validator, route: watched, config: {base_path: /watched, document: *document}}
  - name: tools
    plugin: mcp
    route: orders
    config: {tools: [{name: get_order, description: Reads an order., path: "/orders/{id}"}]}
`

func TestRequestValidator(t *testing.T) {
	host := workspace(t, validated)
	jsonType := map[string]string{"Content-Type": "application/json"}
	for _, test := range []struct {
		method, path, body string
		status             int
		answer             string
	}{
		{"GET", "/shop/orders?limit=100", "", 200, `"uri":"/orders?limit=100"`},
		{"GET", "/shop/orders/42", "", 200, `"uri":"/orders/42"`},
		// The body arrives as the client sent it.
		{"POST", "/shop/orders", `{ "items": [1], "note": null }`, 200, `{ \"items\": [1], \"note\": null }`},
		{"GET", "/shop/orders?limit=101", "", 400, "query.limit must be at most 100."},
		{"GET", "/shop/orders?debug", "", 400, `query has an unknown parameter: \"debug\".`},
		{"GET", "/shop/orders/abc", "", 400, "path.id must be of type integer."},
		{"POST", "/shop/orders", `{"items":["1"]}`, 400, "body.items[0] must be of type integer."},
		{"POST", "/shop/orders", `{"items":[1],"items":[]}`, 400, "body has the same field twice."},
		{"POST", "/shop/orders", "", 400, "body is required."},
		{"POST", "/shop/orders", `{"items":[` + strings.Repeat("1,", 600000) + `1]}`, 413, "request_too_large"},
		{"DELETE", "/shop/orders", "", 405, "method_not_allowed"},
		{"GET", "/shop/admin", "", 404, "unknown_operation"},
		{"GET", "/shop/orders/%2e%2e/admin", "", 404, "unknown_operation"},
		{"DELETE", "/watched/orders", "", 200, `"uri":"/orders"`},
		// The call of a tool is a request like the others.
		{"POST", "/shop/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_order","arguments":{"id":"42"}}}`, 200, `\/orders\/42`},
		{"POST", "/shop/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_order","arguments":{"id":"abc"}}}`, 200, "path.id must be of type integer."},
	} {
		response, answer := send(t, host, test.method, test.path, test.body, jsonType)
		if response.StatusCode != test.status || !strings.Contains(answer, test.answer) {
			t.Errorf("%s %s %.60s: got %d %.300s", test.method, test.path, test.body, response.StatusCode, answer)
		}
	}
	response, _ := send(t, host, http.MethodPost, "/shop/orders", "items=1", map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if response.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("a form got %d", response.StatusCode)
	}
}
