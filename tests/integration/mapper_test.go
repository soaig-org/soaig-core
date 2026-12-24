//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const mapped = `
services: [{name: api, host: echo, port: 8080, retries: 0}, {name: slow, host: echo, port: 8080, read_timeout: 200, retries: 0}, {name: closed, host: echo, port: 9, retries: 0}]
routes:
  - {name: both, service: api, hosts: [HOST], paths: [/both]}
  - {name: slow, service: slow, hosts: [HOST], paths: [/slow]}
  - {name: closed, service: closed, hosts: [HOST], paths: [/closed]}
  - {name: cached, service: api, hosts: [HOST], paths: [/cached]}
  - {name: loops, service: api, hosts: [HOST], paths: [/loops]}
  - {name: grows, service: api, hosts: [HOST], paths: [/grows]}
plugins:
  - {name: metrics, plugin: prometheus}
  - {name: late, plugin: response-transformer, config: {headers: {set: {X-Late: "1"}}}}
  - name: both
    plugin: data-mapper
    route: both
    config:
      request: {filter: "{ id: .order.number, total: ([.order.items[].price] | add) }"}
      response: {filter: "{ received: (.body | if . == \"\" then null else fromjson end), method, type: .headers[\"content-type\"] }"}
      max_body_size: 2000
  - {name: slow, plugin: data-mapper, route: slow, config: {response: {filter: .}}}
  - {name: closed, plugin: data-mapper, route: closed, config: {response: {filter: .}}}
  - {name: cached, plugin: data-mapper, route: cached, config: {response: {filter: "{ method }"}}}
  - {name: cache, plugin: response-cache, route: cached, config: {ttl: 60}}
  - {name: loops, plugin: data-mapper, route: loops, config: {request: {filter: "def f: f; f"}, timeout: 200}}
  - {name: grows, plugin: data-mapper, route: grows, config: {request: {filter: "def f: 1 + f; f"}, timeout: 200}}
`

const order = `{"order":{"number":42,"items":[{"price":49.9},{"price":12.5}]}}`

func TestDataMapper(t *testing.T) {
	host := workspace(t, mapped)
	engineAnswers(t, host)
	result := func(method string) string {
		return fmt.Sprintf(`{"received":{"id":42,"total":62.4},"method":%q,"type":"application/json"}`, method)
	}
	for _, test := range []struct {
		method, path, body string
		status             int
		answer             string
	}{
		{"POST", "/both", order, 200, result("POST")},
		{"PATCH", "/both", order, 200, result("PATCH")},
		{"GET", "/both", "", 200, `{"received":null,"method":"GET","type":null}`},
		// The error of the service, as it is.
		{"POST", "/both/status/404", order, 404, `"uri":"/status/404"`},
		{"POST", "/both", "{", 400, "invalid_json"},
		{"POST", "/both", `{"order":1}`, 422, "mapping_failed"},
		{"POST", "/both", `"` + strings.Repeat("a", 2000) + `"`, 413, "request_too_large"},
		{"GET", "/both/bytes/2001", "", 502, "response_too_large"},
		{"GET", "/both/bytes/10", "", 502, "mapping_failed"},
		{"GET", "/both/stream/1000", "", 502, "response_is_stream"},
		{"GET", "/slow/delay/1000", "", 504, "upstream_timeout"},
		{"GET", "/closed", "", 502, "upstream_unreachable"},
	} {
		response, body := send(t, host, test.method, test.path, test.body, nil)
		if response.StatusCode != test.status || !strings.Contains(body, test.answer) {
			t.Errorf("%s %s %s: got %d %s", test.method, test.path, test.body, response.StatusCode, body)
		}
		if response.Header.Get("X-Late") != "1" {
			t.Errorf("%s: the other plugins did not see the answer", test.path)
		}
	}

	waitForMetrics(t, `soaig_http_upstream_duration_seconds_count{workspace="testdatamapper",service="slow",route="slow"} `)
}

// An upgraded connection, or bytes that the filter cannot read, would let the client
// receive what the filter hides.
func TestDataMapperHasNoWayAround(t *testing.T) {
	host := workspace(t, mapped)
	engineAnswers(t, host)
	response, _ := send(t, host, "GET", "/both/upgrade", "", map[string]string{"Connection": "Upgrade", "Upgrade": "websocket"})
	if response.StatusCode != http.StatusUpgradeRequired {
		t.Errorf("the connection was upgraded: %d", response.StatusCode)
	}
	_, body := send(t, host, "GET", "/both", "", map[string]string{"Range": "bytes=0-10", "Accept-Encoding": "gzip"})
	if !strings.HasPrefix(body, `{"received":null`) {
		t.Errorf("got %s", body)
	}
	response, _ = send(t, host, "GET", "/.soaig/held", "", nil)
	if response.StatusCode != http.StatusNotFound {
		t.Errorf("the inner location answers %d", response.StatusCode)
	}
	response, body = send(t, host, "HEAD", "/both", "", nil)
	if response.StatusCode != 200 || body != "" || response.ContentLength > 0 {
		t.Errorf("HEAD: got %d, %d bytes", response.StatusCode, response.ContentLength)
	}
}

// The cache keeps what the filter gave, and not the answer of the service.
func TestDataMapperFillsTheCache(t *testing.T) {
	host := workspace(t, mapped)
	engineAnswers(t, host)
	const answer = `{"method":"GET"}`
	eventually(t, "Soaig; hit "+answer, func() string {
		response, body := send(t, host, "GET", "/cached", "", nil)
		if body != answer {
			t.Errorf("got %d %s", response.StatusCode, body)
		}
		return response.Header.Get("Cache-Status") + " " + body
	})
}

func TestDataMapperSurvivesItsFilters(t *testing.T) {
	host := workspace(t, mapped)
	for range 10 {
		for _, path := range []string{"/loops", "/grows"} {
			if response, body := send(t, host, "POST", path, "{}", nil); response.StatusCode != 503 || !strings.Contains(body, "mapping_unavailable") {
				t.Errorf("%s: got %d %s", path, response.StatusCode, body)
			}
		}
	}
	engineAnswers(t, host)
}

// engineAnswers waits for the engine, which starts with the first configuration.
func engineAnswers(t *testing.T, host string) {
	t.Helper()
	eventually(t, "200 OK", func() string {
		response, _ := send(t, host, "POST", "/both", order, nil)
		return response.Status
	})
}

func TestFiltersAreChecked(t *testing.T) {
	outcome := manage(t, "POST", "/v1/filters/preview", `{"filter":".a","input":"{\"a\":[1]}"}`, 200)
	if outcome["output"] != "[\n  1\n]" {
		t.Errorf("got %v", outcome)
	}
	outcome = manage(t, "POST", "/v1/filters/preview", `{"filter":"last(range(infinite))","input":"1"}`, 200)
	if problem, _ := outcome["error"].(map[string]any); problem["source"] != "result" {
		t.Errorf("got %v", outcome)
	}

	workspace(t, mapped)
	refused := manage(t, "PUT", "/v1/workspaces/"+strings.ToLower(t.Name())+"/config",
		"format: soaig/v1\nworkspace: "+strings.ToLower(t.Name())+"\nplugins: [{name: bad, plugin: data-mapper, config: {request: {filter: '.a |'}}}]\n", 422)
	if text := fmt.Sprint(refused); !strings.Contains(text, "line 1, column 5: expected term, found the end") {
		t.Errorf("got %s", text)
	}
}
