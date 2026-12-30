//go:build integration

package integration

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const cached = `
services: [{name: api, host: echo, port: 8080}]
routes:
  - {name: open, service: api, hosts: [HOST], paths: [/open]}
  - {name: forced, service: api, hosts: [HOST], paths: [/forced]}
  - {name: private, service: api, hosts: [HOST], paths: [/private]}
  - {name: ruled, service: api, hosts: [HOST], paths: [/ruled]}
  - {name: tools, service: api, hosts: [HOST], paths: [/tools]}
consumers: [{name: ann}, {name: bob}]
plugins:
  - {name: cache, plugin: response-cache, service: api, config: {ttl: 600, generation: GENERATION}}
  - {name: forced, plugin: response-cache, route: forced, config: {ttl: 2, force_ttl: true}}
  - name: ruled
    plugin: response-cache
    route: ruled
    config:
      ttl: 600
      ignore_query_names: ["utm_*"]
      rules:
        - name: signed-in
          conditions: [{field: "REQUEST_COOKIES:session", operator: wildcard, values: ["*"]}]
          cache: false
        - name: short
          conditions:
            - {field: REQUEST_FILENAME, operator: wildcard, values: ["/ruled/*mber"]}
            - {field: "ARGS:page", operator: equals, values: ["1", "2"]}
          ttl: 1
        - name: others
          conditions: [{field: "ARGS:keep", operator: equals, values: ["yes"], not: true}]
          cache: false
  - {name: key, plugin: key-auth, route: private}
  - {name: cors, plugin: cors, route: open, config: {origins: ["https://a.test"]}}
  - {name: quota, plugin: rate-limiting, route: open, config: {limits: [{window: hour, limit: 1000}]}}
  - name: tools
    plugin: mcp
    route: tools
    config: {tools: [{name: number, description: Gives a number, method: GET, path: /number}]}
`

func cacheOf(generation string) string {
	return strings.ReplaceAll(cached, "GENERATION", generation)
}

func TestResponseCache(t *testing.T) {
	host := workspace(t, cacheOf("1"))
	keys := map[string]string{}
	for _, name := range []string{"ann", "bob"} {
		document := `{"name":"` + name + `","consumer":"` + name + `"}`
		keys[name] = manage(t, "POST", "/v1/workspaces/testresponsecache/keys", document, 201)["key"].(string)
	}
	settle(t)

	get := func(path string, headers map[string]string) (*http.Response, string) {
		t.Helper()
		return send(t, host, "GET", path, "", headers)
	}
	// repeat asks twice, and tells whether the second answer came from the cache.
	repeat := func(path string, headers map[string]string) (*http.Response, bool) {
		t.Helper()
		_, first := get(path, headers)
		response, second := get(path, headers)
		hit := response.Header.Get("Cache-Status") == "Soaig; hit"
		if hit != (first == second) {
			t.Errorf("%s: got %q then %q with %v", path, first, second, response.Header)
		}
		return response, hit
	}

	t.Run("serves the answer with its headers", func(t *testing.T) {
		response, hit := repeat("/open/number?ETag=%221%22&X-A=1&X-A=2&Content-Type=text/plain", map[string]string{"Origin": "https://a.test"})
		if !hit || response.Header.Get("Content-Type") != "text/plain" || len(response.Header.Values("X-A")) != 2 ||
			response.Header.Get("Age") == "" || response.ContentLength <= 0 {
			t.Errorf("got %v", response.Header)
		}
		// The other plugins work as if the service had answered.
		if response.Header.Get("RateLimit-Remaining") != "998" || response.Header.Get("Access-Control-Allow-Origin") != "https://a.test" {
			t.Errorf("got %v", response.Header)
		}
		response, _ = get("/open/number?ETag=%221%22&X-A=1&X-A=2&Content-Type=text/plain", nil)
		if response.Header.Get("Cache-Status") != "Soaig; hit" || response.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("got %v", response.Header)
		}
		response, body := get("/open/number?ETag=%221%22&X-A=1&X-A=2&Content-Type=text/plain", map[string]string{"If-None-Match": `"1"`})
		if response.StatusCode != http.StatusNotModified || body != "" {
			t.Errorf("got %d %q", response.StatusCode, body)
		}
	})

	t.Run("follows the service", func(t *testing.T) {
		for query, want := range map[string]bool{
			"Cache-Control=max-age=60": true, "Cache-Control=no-store": false, "Cache-Control=private": false,
			"Set-Cookie=a=1": false, "Vary=*": false, "Vary=Accept-Language": true, "Expires=0": false,
		} {
			name, value, _ := strings.Cut(query, "=")
			if _, hit := repeat("/open/number?"+url.Values{name: {value}}.Encode(), nil); hit != want {
				t.Errorf("%s: got %v from the cache", query, hit)
			}
		}
		_, french := get("/open/number?Vary=Accept-Language", map[string]string{"Accept-Language": "fr"})
		_, english := get("/open/number?Vary=Accept-Language", map[string]string{"Accept-Language": "en"})
		if french == english {
			t.Errorf("both languages received %s", french)
		}
		get("/open/number?Cache-Control=max-age%3D1", nil)
		time.Sleep(1100 * time.Millisecond)
		if response, _ := get("/open/number?Cache-Control=max-age%3D1", nil); response.Header.Get("Cache-Status") == "Soaig; hit" {
			t.Error("an answer was served after its time")
		}
		get("/open/bytes/2000000", nil)
		if response, _ := get("/open/bytes/2000000", nil); response.Header.Get("Cache-Status") != "Soaig; fwd=miss" {
			t.Error("an answer larger than max_bytes was kept")
		}
	})

	t.Run("forces the duration", func(t *testing.T) {
		for query, want := range map[string]bool{
			"Cache-Control=no-cache": true, "Expires=0": true, "Cache-Control=no-store": false,
			"Cache-Control=private": false, "Set-Cookie=a=1": false,
		} {
			name, value, _ := strings.Cut(query, "=")
			if _, hit := repeat("/forced/number?"+url.Values{name: {value}}.Encode(), nil); hit != want {
				t.Errorf("%s: got %v from the cache", query, hit)
			}
		}
		get("/forced/number?Cache-Control=max-age%3D600", nil)
		time.Sleep(2100 * time.Millisecond)
		response, _ := get("/forced/number?Cache-Control=max-age%3D600", nil)
		if response.Header.Get("Cache-Status") == "Soaig; hit" {
			t.Error("the duration of the service won over the forced one")
		}
		if got := response.Header.Get("Cache-Control"); got != "max-age=600" {
			t.Errorf("the client received Cache-Control: %q", got)
		}
	})

	t.Run("follows the rules", func(t *testing.T) {
		status := func(path string, headers map[string]string) string {
			t.Helper()
			response, _ := get(path, headers)
			return response.Header.Get("Cache-Status")
		}
		if _, hit := repeat("/ruled/number?keep=yes", nil); !hit {
			t.Error("an answer without a rule was not kept")
		}
		if got := status("/ruled/number?utm_source=mail&keep=yes", nil); got != "Soaig; hit" {
			t.Errorf("got %q with another utm_source", got)
		}
		for path, headers := range map[string]map[string]string{
			"/ruled/number": nil, "/ruled/number?keep=yes": {"Cookie": "a=1; session=2"},
		} {
			status(path, headers)
			if got := status(path, headers); got != "Soaig; fwd=bypass" {
				t.Errorf("%s: got %q", path, got)
			}
		}
		if _, hit := repeat("/ruled/number?page=2", nil); !hit {
			t.Error("an answer with a short duration was not kept")
		}
		time.Sleep(1100 * time.Millisecond)
		if got := status("/ruled/number?page=2", nil); got != "Soaig; fwd=miss; stored" {
			t.Errorf("got %q after the duration of the rule", got)
		}
	})

	t.Run("does not mix the clients", func(t *testing.T) {
		ann, bob := map[string]string{"X-API-Key": keys["ann"]}, map[string]string{"X-API-Key": keys["bob"]}
		if _, hit := repeat("/private/number", ann); !hit {
			t.Error("the answer of ann was not kept")
		}
		_, first := get("/private/number", ann)
		if _, second := get("/private/number", bob); first == second {
			t.Error("bob received the answer of ann")
		}
		if response, _ := get("/private/number", nil); response.StatusCode != http.StatusUnauthorized {
			t.Errorf("got %d without a key", response.StatusCode)
		}
	})

	t.Run("does not keep half an answer", func(t *testing.T) {
		for range 2 {
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, gateway+"/open/cut", nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Host = host
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if status := response.Header.Get("Cache-Status"); status == "Soaig; hit" {
				t.Error("the start of an answer was kept")
			}
		}
	})

	t.Run("answers the tools of agents", func(t *testing.T) {
		use := func() string {
			response, body := send(t, host, "POST", "/tools/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"number","arguments":{}}}`,
				map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream"})
			if response.StatusCode != http.StatusOK || !strings.Contains(body, `"text"`) {
				t.Fatalf("got %d %s", response.StatusCode, body)
			}
			return body
		}
		if first, second := use(), use(); first != second {
			t.Errorf("got %s then %s", first, second)
		}
	})

	t.Run("forgets", func(t *testing.T) {
		_, first := get("/open/number", nil)
		send(t, host, "PUT", "/open/number", "{}", nil)
		_, second := get("/open/number", nil)
		if first == second {
			t.Error("an answer survived a change")
		}
		apply(t, "testresponsecache", cacheOf("2"))
		if _, third := get("/open/number", nil); second == third {
			t.Error("an answer survived a new generation")
		}
	})

	waitForMetrics(t, `soaig_cache_requests_total{workspace="testresponsecache",route="tools",result="hit"}`)
}
