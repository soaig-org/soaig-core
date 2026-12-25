//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const firewall = `
services: [{name: api, host: echo, port: 8080}]
routes:
  - {name: detect, service: api, hosts: [HOST], paths: [/detect]}
  - {name: block, service: api, hosts: [HOST], paths: [/block]}
  - {name: except, service: api, hosts: [HOST], paths: [/except]}
plugins:
  - {name: countries, plugin: geoip}
  - {name: detect, plugin: waf, route: detect}
  - {name: block, plugin: waf, route: block, config: {mode: block, max_body_size: 1000, rules: [{name: no-legacy, field: REQUEST_FILENAME, pattern: "/legacy"}, {name: no-private, field: REQUEST_FILENAME, pattern: "^/block/private"}, {name: office, conditions: [{field: REQUEST_FILENAME, operator: starts_with, values: [/block/admin]}, {field: CLIENT_IP, operator: in_range, values: [192.0.2.0/24], not: true}]}, {name: inside, conditions: [{field: REQUEST_FILENAME, operator: starts_with, values: [/block/inside]}, {field: CLIENT_IP, operator: in_range, values: ["0.0.0.0/0", "::/0"], not: true}]}]}}
  - name: except
    plugin: waf
    route: except
    config: {mode: block, exceptions: [{rule: 942100, field: "ARGS:json.items.*.note"}]}
`

func TestFirewall(t *testing.T) {
	host := workspace(t, firewall)
	const (
		query   = "?id=1%27%20OR%20%271%27=%271"
		harmful = `{"items":[{"note":"1' OR '1'='1"}]}`
	)
	for _, test := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"GET", "/block/orders/42?sort=name", "", 200, ""},
		{"PATCH", "/block/orders/42", `{"quantity":2}`, 200, ""},
		{"GET", "/block/orders" + query, "", 403, "request_blocked"},
		{"POST", "/block/orders", harmful, 403, "request_blocked"},
		{"POST", "/block/orders", `{"a":`, 400, "bad_request"},
		{"POST", "/block/orders", `"` + strings.Repeat("a", 1000) + `"`, 413, "request_too_large"},
		{"GET", "/block/legacy", "", 403, "request_blocked"},
		{"GET", "/block/private", "", 403, "request_blocked"},
		{"GET", "//block/./private", "", 403, "request_blocked"},
		{"GET", "/block/admin", "", 403, "request_blocked"},
		{"GET", "/block/inside", "", 200, ""},
		{"GET", "/detect/orders" + query, "", 200, ""},
		{"POST", "/except/orders", harmful, 200, ""},
		{"GET", "/except/orders" + query, "", 403, "request_blocked"},
	} {
		response, body := send(t, host, test.method, test.path, test.body, map[string]string{"Content-Type": "application/json"})
		if response.StatusCode != test.status || !strings.Contains(body, test.code) {
			t.Errorf("%s %s %s: got %d %s", test.method, test.path, test.body, response.StatusCode, body)
		}
	}

	want := `soaig_waf_requests_total{workspace="testfirewall",route="detect",finding="attack",refused="false"} 1`
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, body := call(t, http.MethodGet, status+"/metrics", "", nil); strings.Contains(body, want) {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("missing %s in:\n%s", want, body)
		}
	}
}

// The gateways tell the control plane what they found, for the portal.
func TestFindings(t *testing.T) {
	host := workspace(t, firewall)
	// The private network of the tests has no country, XX. PostgreSQL refuses a NUL in a JSON document: the report would be lost.
	send(t, host, "GET", "/detect/orders?a%00b=1%27%20OR%20%271%27=%271", "", nil)
	send(t, host, "GET", "/block/legacy", "", nil)

	var got string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		var found []string
		for _, item := range manage(t, "GET", "/v1/findings", "", 200)["requests"].([]any) {
			if entry := item.(map[string]any); entry["workspace"] == "testfindings" {
				rules, _ := json.Marshal(entry["rules"])
				found = append(found, fmt.Sprintf("%v %v %v %s", entry["path"], entry["country"], entry["refused"], rules))
			}
		}
		slices.Sort(found)
		got = strings.Join(found, "\n")
		if len(found) == 2 && strings.HasPrefix(found[0], `/block/legacy XX true [{"fields":["REQUEST_FILENAME"],"name":"no-legacy"}`) &&
			strings.HasPrefix(found[1], "/detect/orders XX false ") && strings.Contains(found[1], `"ARGS:a?b"`) {
			return
		}
	}
	t.Errorf("got %s", got)
}
