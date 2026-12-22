//go:build integration

package integration

import (
	"net/http"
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
  - {name: detect, plugin: waf, route: detect}
  - {name: block, plugin: waf, route: block, config: {mode: block, max_body_size: 1000, rules: [{name: no-legacy, field: REQUEST_FILENAME, pattern: "/legacy"}]}}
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
