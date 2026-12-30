//go:build integration && installed

// tests/marketplace.sh runs this file once the plugin is installed: the image does not have it.

package integration

import (
	"bufio"
	"compress/gzip"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const compressed = `
services: [{name: api, host: echo, port: 8080}]
routes:
  - {name: any, service: api, hosts: [HOST], paths: [/any]}
  - {name: brotli, service: api, hosts: [HOST], paths: [/brotli]}
  - {name: mapped, service: api, hosts: [HOST], paths: [/mapped]}
  - {name: cached, service: api, hosts: [HOST], paths: [/cached]}
  - {name: open, service: api, hosts: [HOST], paths: [/open]}
plugins:
  - {name: any, plugin: compression, route: any, config: {min_bytes: 1, types: [application/json, text/event-stream]}}
  - {name: brotli, plugin: compression, route: brotli, config: {min_bytes: 1, encodings: [br], with_cookies: true}}
  - {name: mapped, plugin: compression, route: mapped}
  - {name: map, plugin: data-mapper, route: mapped, config: {response: {filter: "{numbers: [range(500)]}"}}}
  - {name: cached, plugin: compression, route: cached, config: {min_bytes: 1}}
  - {name: cache, plugin: response-cache, route: cached, config: {ttl: 600}}
`

func TestCompression(t *testing.T) {
	host := workspace(t, compressed)
	get := func(path, accepted string, headers map[string]string) (*http.Response, string) {
		t.Helper()
		all := map[string]string{"Accept-Encoding": accepted}
		for name, value := range headers {
			all[name] = value
		}
		return send(t, host, "GET", path, "", all)
	}
	unzip := func(body string) string {
		t.Helper()
		reader, err := gzip.NewReader(strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}

	t.Run("gives what the client accepts", func(t *testing.T) {
		for _, test := range []struct{ path, accepted, want string }{
			{"/any/a", "gzip, deflate, br, zstd", "zstd"},
			{"/any/a", "gzip, deflate, br", "br"},
			{"/any/a", "gzip", "gzip"},
			{"/any/a", "deflate", ""},
			{"/brotli/a", "gzip, br", "br"},
			{"/brotli/a", "gzip, zstd", ""},
			{"/open/a", "gzip", ""},
		} {
			response, _ := get(test.path, test.accepted, nil)
			if got := response.Header.Get("Content-Encoding"); got != test.want {
				t.Errorf("%s with %s: got %q, want %q", test.path, test.accepted, got, test.want)
			}
			if varies := response.Header.Get("Vary") == "Accept-Encoding"; varies == (test.path == "/open/a") {
				t.Errorf("%s with %s: got %v", test.path, test.accepted, response.Header)
			}
		}
		response, body := get("/any/a", "gzip", nil)
		if response.ContentLength != -1 || decode(t, unzip(body)).URI != "/a" {
			t.Errorf("got %v %q", response.Header, body)
		}
	})

	t.Run("protects the answers to a browser", func(t *testing.T) {
		cookie := map[string]string{"Cookie": "session=1"}
		if response, _ := get("/any/a", "gzip", cookie); response.Header.Get("Content-Encoding") != "" {
			t.Errorf("got %v", response.Header)
		}
		if response, _ := get("/brotli/a", "br", cookie); response.Header.Get("Content-Encoding") != "br" {
			t.Errorf("got %v", response.Header)
		}
	})

	t.Run("sends the events of a stream at once", func(t *testing.T) {
		request, _ := http.NewRequestWithContext(t.Context(), "GET", gateway+"/any/stream/10", nil)
		request.Host = host
		request.Header.Set("Accept-Encoding", "gzip")
		start := time.Now()
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		reader, err := gzip.NewReader(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(reader).ReadString('\n')
		// The whole stream takes a second.
		if took := time.Since(start); err != nil || line != "data: 0\n" || took > 700*time.Millisecond {
			t.Errorf("got %q after %s: %v", line, took, err)
		}
	})

	t.Run("compresses what another plugin made", func(t *testing.T) {
		response, body := get("/mapped/a", "gzip", nil)
		if response.Header.Get("Content-Encoding") != "gzip" || !strings.HasPrefix(unzip(body), `{"numbers":[0,1,`) {
			t.Errorf("got %v %q", response.Header, body)
		}
	})

	t.Run("lets the cache keep the answer as it is", func(t *testing.T) {
		number := "/cached/number?" + url.Values{"Content-Type": {"application/json"}}.Encode()
		_, first := get(number, "gzip", nil)
		response, second := get(number, "identity", nil)
		if response.Header.Get("Cache-Status") != "Soaig; hit" || unzip(first) != second {
			t.Errorf("got %q then %q with %v", first, second, response.Header)
		}
	})
}
