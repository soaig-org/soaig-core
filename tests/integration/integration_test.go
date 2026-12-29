//go:build integration

// Package integration tests a running stack from the outside: the Admin API on
// one side, the gateway on the other.
package integration

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/testcert"
)

var (
	admin   = os.Getenv("SOAIG_ADMIN_URL")
	token   = os.Getenv("SOAIG_ADMIN_TOKEN")
	gateway = os.Getenv("SOAIG_GATEWAY_URL")
	status  = os.Getenv("SOAIG_STATUS_URL")
)

var client = &http.Client{Timeout: 20 * time.Second}

func call(t *testing.T, method, url, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	// Not t.Context(), which is over when the cleanup runs.
	request, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range headers {
		if name == "Host" {
			request.Host = value
		}
		request.Header.Set(name, value)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(content)
}

func manage(t *testing.T, method, path, body string, want int) map[string]any {
	t.Helper()
	response, content := call(t, method, admin+path, body, map[string]string{"Authorization": "Bearer " + token})
	if response.StatusCode != want {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, response.StatusCode, want, content)
	}
	document := map[string]any{}
	if content != "" {
		if err := json.Unmarshal([]byte(content), &document); err != nil {
			t.Fatal(err)
		}
	}
	return document
}

// settle waits until every live data plane runs the latest snapshot.
func settle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		healthy := 0
		for _, item := range manage(t, "GET", "/v1/data-planes", "", 200)["items"].([]any) {
			switch item.(map[string]any)["state"] {
			case "healthy":
				healthy++
			case "outdated":
				healthy = -1000
			}
		}
		if healthy > 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the data planes do not follow the configuration")
}

// workspace applies a configuration in a workspace of its own. Its routes must
// use the host "<name>.test".
func workspace(t *testing.T, file string) string {
	t.Helper()
	name := strings.ToLower(t.Name())
	manage(t, "POST", "/v1/workspaces", `{"name":"`+name+`"}`, 201)
	t.Cleanup(func() {
		empty := "format: soaig/v1\nworkspace: " + name + "\nupstreams:\nservices:\nroutes:\nconsumers:\nkeys:\nplugins:\n"
		manage(t, "PUT", "/v1/workspaces/"+name+"/config", empty, 200)
		manage(t, "DELETE", "/v1/workspaces/"+name, "", 204)
	})
	apply(t, name, file)
	return name + ".test"
}

func apply(t *testing.T, name, file string) {
	t.Helper()
	file = "format: soaig/v1\nworkspace: " + name + "\n" + strings.ReplaceAll(file, "HOST", name+".test")
	manage(t, "PUT", "/v1/workspaces/"+name+"/config", file, 200)
	settle(t)
}

func send(t *testing.T, host, method, path, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	all := map[string]string{"Host": host}
	for name, value := range headers {
		all[name] = value
	}
	return call(t, method, gateway+path, body, all)
}

type echo struct {
	Method, URI, Host, Body string
	Headers                 map[string]string
}

func decode(t *testing.T, body string) echo {
	t.Helper()
	var e echo
	if err := json.Unmarshal([]byte(body), &e); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return e
}

const plain = `
services: [{name: echo, host: echo, port: 8080}]
routes: [{name: all, service: echo, hosts: [HOST]}]
`

// An API described with OpenAPI becomes a server of tools for agents.
func TestMCP(t *testing.T) {
	const document = `
openapi: 3.0.3
paths:
  /orders/{id}:
    get:
      operationId: getOrder
      parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
      - {name: tag, in: query, schema: {type: array, items: {type: string}}}
    delete: {operationId: deleteOrder}
  /status/{code}:
    get: {operationId: getStatus}
  /admin:
    get: {operationId: getAdmin}
`
	proposed := manage(t, "POST", "/v1/mcp/tools", document, 200)["tools"].([]any)
	proposed[0].(map[string]any)["view"] = "data"
	tools, err := json.Marshal(proposed)
	if err != nil {
		t.Fatal(err)
	}
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes:
  - {name: api, service: echo, hosts: [HOST], paths: [/api]}
  - {name: admin, service: echo, hosts: [HOST], paths: [/api/admin]}
plugins:
  - {name: tools, plugin: mcp, route: api, config: {tools: `+string(tools)+`}}
`)
	ask := func(method, params string, headers map[string]string) string {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
		response, answer := send(t, host, "POST", "/api/mcp", body, headers)
		if response.StatusCode != 200 {
			t.Errorf("%s: got %d: %s", method, response.StatusCode, answer)
		}
		return answer
	}
	result := func(answer string) (text string, failed bool) {
		t.Helper()
		var message struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if err := json.Unmarshal([]byte(answer), &message); err != nil || len(message.Result.Content) != 1 {
			t.Fatalf("%v: %s", err, answer)
		}
		return message.Result.Content[0].Text, message.Result.IsError
	}

	if got := ask("initialize", `{"protocolVersion":"2025-11-25"}`, nil); !strings.Contains(got, `"protocolVersion":"2025-11-25"`) {
		t.Errorf("got %s", got)
	}
	// Neither the tools that write, nor what belongs to another route.
	got := ask("tools/list", "{}", nil)
	if !strings.Contains(got, "getOrder") || strings.Contains(got, "deleteOrder") || strings.Contains(got, "getAdmin") {
		t.Errorf("got %s", got)
	}

	if got := ask("resources/read", `{"uri":"ui://soaig/data"}`, nil); !strings.Contains(got, "<!doctype html>") {
		t.Errorf("got %s", got)
	}

	modern := map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call", "Mcp-Name": "getOrder"}
	text, failed := result(ask("tools/call", `{"name":"getOrder","arguments":{"id":"a/b","tag":["x","y"]},"_meta":{
		"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}`, modern))
	if e := decode(t, text); failed || e.Method != "GET" || e.URI != "/orders/a%2Fb?tag=x&tag=y" || e.Body != "" {
		t.Errorf("got %s", text)
	}
	for _, code := range []string{"204", "404", "503"} {
		text, failed := result(ask("tools/call", `{"name":"getStatus","arguments":{"code":"`+code+`"}}`, nil))
		if !strings.Contains(text, code) || failed != (code != "204") {
			t.Errorf("%s: got %v %s", code, failed, text)
		}
	}
	if _, failed := result(ask("tools/call", `{"name":"getAdmin"}`, nil)); !failed {
		t.Error("a tool reached another route")
	}
}

// Each consumer sees and calls its own tools, and nobody goes around them.
func TestToolsByConsumer(t *testing.T) {
	digest := func(key string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(key))) }
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes: [{name: api, service: echo, hosts: [HOST], paths: [/api]}]
consumers: [{name: reader}, {name: boss, groups: [admins]}]
keys:
  - {name: reader, consumer: reader, sha256: `+digest("tool-acl-reader")+`}
  - {name: boss, consumer: boss, sha256: `+digest("tool-acl-boss")+`}
plugins:
  - {name: key, plugin: key-auth, route: api}
  - name: rights
    plugin: tool-acl
    route: api
    config: {everyone: [get_*], rules: [{groups: [admins], tools: [delete_order]}]}
  - name: tools
    plugin: mcp
    route: api
    config:
      tools:
        - {name: get_order, description: Reads an order., path: "/orders/{id}"}
        - {name: delete_order, description: Deletes an order., method: DELETE, path: "/orders/{id}"}
        - {name: export_orders, description: Exports the orders., path: /export}
`)
	for key, want := range map[string]struct {
		tools   string
		deletes bool
	}{
		"tool-acl-reader": {"[get_order]", false},
		"tool-acl-boss":   {"[get_order delete_order]", true},
	} {
		headers := map[string]string{"X-API-Key": key}
		_, answer := send(t, host, "POST", "/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, headers)
		var list struct {
			Result struct{ Tools []struct{ Name string } }
		}
		if err := json.Unmarshal([]byte(answer), &list); err != nil {
			t.Fatalf("%v: %s", err, answer)
		}
		var names []string
		for _, tool := range list.Result.Tools {
			names = append(names, tool.Name)
		}
		if got := fmt.Sprint(names); got != want.tools {
			t.Errorf("%s: got %s", key, got)
		}
		_, answer = send(t, host, "POST", "/api/mcp",
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"delete_order","arguments":{"id":"42"}}}`, headers)
		if got := strings.Contains(answer, `\"DELETE\"`); got != want.deletes || !got && !strings.Contains(answer, "Unknown tool: delete_order") {
			t.Errorf("%s: got %s", key, answer)
		}
		if response, _ := send(t, host, "DELETE", "/api/orders/42", "", headers); response.StatusCode != http.StatusForbidden {
			t.Errorf("%s: a direct call got %d", key, response.StatusCode)
		}
	}
}

func TestPortal(t *testing.T) {
	response, page := call(t, http.MethodGet, admin+"/portal/", "", nil)
	script := regexp.MustCompile(`/portal/assets/[^"]+\.js`).FindString(page)
	if response.StatusCode != http.StatusOK || script == "" {
		t.Fatalf("got %d %s", response.StatusCode, page)
	}
	if response, _ := call(t, http.MethodGet, admin+script, "", nil); response.StatusCode != http.StatusOK {
		t.Errorf("%s: got %d", script, response.StatusCode)
	}
}

func TestMetricsOfTheControlPlane(t *testing.T) {
	response, body := call(t, http.MethodGet, admin+"/metrics", "", map[string]string{"Authorization": "Bearer " + token})
	// The gateway and the control plane come from the same sources.
	if response.StatusCode != http.StatusOK || !strings.Contains(body, `soaig_gateways_to_upgrade{cluster=""} 0`) {
		t.Errorf("got %d %s", response.StatusCode, body)
	}
}

func TestLoadOfTheWorkers(t *testing.T) {
	type fleet struct {
		Items []struct {
			Status struct {
				Workers          int   `json:"workers"`
				ConnectionsLimit int   `json:"connections_limit"`
				Saturated        *bool `json:"saturated"`
				WorkerLoad       []struct {
					CPU float64 `json:"cpu"`
				} `json:"worker_load"`
			} `json:"status"`
		} `json:"items"`
	}
	told := func() bool {
		_, body := call(t, http.MethodGet, admin+"/v1/data-planes", "", map[string]string{"Authorization": "Bearer " + token})
		var nodes fleet
		if json.Unmarshal([]byte(body), &nodes) != nil || len(nodes.Items) == 0 {
			return false
		}
		status := nodes.Items[0].Status
		return status.Saturated != nil && status.ConnectionsLimit > 0 && len(status.WorkerLoad) == status.Workers &&
			status.WorkerLoad[0].CPU > 0
	}
	// The gateway sends its status every 10 seconds.
	for deadline := time.Now().Add(30 * time.Second); !told(); time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the load of a worker is missing")
		}
	}
}

func TestProxy(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080, path: /base}]
routes:
  - {name: api, service: echo, hosts: [HOST], paths: [/api]}
  - {name: keep, service: echo, hosts: [HOST], paths: [/keep], strip_path: false, preserve_host: true}
  - {name: exact, service: echo, hosts: [HOST], paths: [/keep, /only], path_type: exact}
  - {name: post, service: echo, hosts: [HOST], paths: [/api], methods: [POST], headers: {X-Version: ["2"]}}
`)
	for path, want := range map[string]string{
		"/api":                 "/base",
		"/api/a?b=c&d=%2F":     "/base/a?b=c&d=%2F",
		"/api/a%2Fb/%C3%A9":    "/base/a%2Fb/%C3%A9",
		"/keep/a":              "/base/keep/a",
		"/keep":                "/base",
		"//api///a":            "/base/a",
		"/nope/../api/./x":     "/base/x",
		"/nope/%2e%2e/api/%41": "/base/A",
	} {
		response, body := send(t, host, "GET", path, "", nil)
		if response.StatusCode != 200 || decode(t, body).URI != want {
			t.Errorf("%s: got %d, %s", path, response.StatusCode, body)
		}
	}
	for _, path := range []string{"/", "/apis", "/only/a", "/api/../other"} {
		if response, body := send(t, host, "GET", path, "", nil); response.StatusCode != 404 || !strings.Contains(body, "route_not_found") {
			t.Errorf("%s: got %d, %s", path, response.StatusCode, body)
		}
	}
	_, body := send(t, host, "POST", "/api", strings.Repeat("x", 1<<20), map[string]string{"X-Version": "2", "X-Forwarded-Proto": "https"})
	got := decode(t, body)
	if got.Method != "POST" || len(got.Body) != 1<<20 || got.Host != "echo:8080" || got.Headers["x-forwarded-host"] != host || got.Headers["x-forwarded-proto"] != "http" {
		t.Errorf("%s %s, %d bytes, %v", got.Method, got.Host, len(got.Body), got.Headers)
	}
	_, body = send(t, host, "GET", "/api", "", map[string]string{"X-Forwarded-For": "203.0.113.9"})
	if got := decode(t, body); got.Headers["x-forwarded-for"] != "203.0.113.9, "+got.Headers["x-real-ip"] {
		t.Errorf("%v", got.Headers)
	}
	if _, body := send(t, host, "GET", "/keep/a", "", nil); decode(t, body).Host != host {
		t.Errorf("%s", body)
	}
	if response, body := send(t, host, "POST", "/api", strings.Repeat("x", 11<<20), nil); response.StatusCode != 413 || !strings.Contains(body, "request_too_large") {
		t.Errorf("got %d, %.200s", response.StatusCode, body)
	}
	if response, body := send(t, host, "HEAD", "/api", "", nil); response.StatusCode != 200 || body != "" {
		t.Errorf("got %d, %q", response.StatusCode, body)
	}
}

// A disabled route must not leave its requests to a wider one, which may have no
// authentication.
func TestDisabled(t *testing.T) {
	host := workspace(t, `
services:
  - {name: echo, host: echo, port: 8080}
  - {name: stopped, host: echo, port: 8080, enabled: false}
routes:
  - {name: all, service: echo, hosts: [HOST], paths: [/]}
  - {name: admin, service: echo, hosts: [HOST], paths: [/admin], enabled: false}
  - {name: stopped, service: stopped, hosts: [HOST], paths: [/stopped]}
`)
	for path, want := range map[string]struct {
		status int
		text   string
	}{
		"/other":   {200, `"/other"`},
		"/admin/a": {503, "route_disabled"},
		"/stopped": {503, "service_disabled"},
	} {
		if response, body := send(t, host, "GET", path, "", nil); response.StatusCode != want.status || !strings.Contains(body, want.text) {
			t.Errorf("%s: got %d, %s", path, response.StatusCode, body)
		}
	}
}

// A route without host serves the hosts of its workspace, and nothing else.
func TestHostsOfTheWorkspace(t *testing.T) {
	name := strings.ToLower(t.Name())
	host, moved := name+".test", name+"-moved.test"
	manage(t, "POST", "/v1/workspaces", `{"name":"`+name+`","hosts":["`+host+`"]}`, 201)
	t.Cleanup(func() {
		empty := "format: soaig/v1\nworkspace: " + name + "\nservices:\nroutes:\n"
		manage(t, "PUT", "/v1/workspaces/"+name+"/config", empty, 200)
		manage(t, "DELETE", "/v1/workspaces/"+name, "", 204)
	})
	apply(t, name, `
services: [{name: echo, host: echo, port: 8080}]
routes: [{name: all, service: echo, paths: [/followed]}]
`)
	status := func(host string, want int) {
		t.Helper()
		if response, body := send(t, host, "GET", "/followed", "", nil); response.StatusCode != want {
			t.Errorf("%s: got %d, want %d: %s", host, response.StatusCode, want, body)
		}
	}
	status(host, 200)
	status(moved, 404)

	manage(t, "PUT", "/v1/workspaces/"+name, `{"hosts":["`+moved+`"]}`, 200)
	settle(t)
	status(host, 404)
	status(moved, 200)
}

// The service builds its links with the port that the client called, whatever the
// port on which the gateway listens.
func TestForwardedPort(t *testing.T) {
	host := workspace(t, plain)
	insecure := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // #nosec G402 -- certificate of the test stack
	t.Cleanup(insecure.CloseIdleConnections)
	secure := &http.Client{Timeout: 20 * time.Second, Transport: insecure}
	for _, c := range []struct {
		client          *http.Client
		url, host, want string
	}{
		{client, gateway, host + ":8020", "8020"},
		{client, gateway, host, "80"},
		{secure, "https://" + os.Getenv("SOAIG_HTTPS_ADDRESS"), host + ":9443", "9443"},
		{secure, "https://" + os.Getenv("SOAIG_HTTPS_ADDRESS"), host, "443"},
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, c.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = c.host
		request.Header.Set("X-Forwarded-Port", "1")
		// Only believed from a trusted proxy, see tests/proxies.sh.
		request.Header.Set("X-Forwarded-Proto", map[string]string{"http": "https", "https": "http"}[request.URL.Scheme])
		response, err := c.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		headers := decode(t, string(body)).Headers
		if port, scheme := headers["x-forwarded-port"], headers["x-forwarded-proto"]; port != c.want || scheme != request.URL.Scheme {
			t.Errorf("%s called as %s: got %s on port %q, want %s", c.url, c.host, scheme, port, c.want)
		}
	}
}

// The same host and path: the calls in clear go to HTTPS, which serves them.
func TestRedirectToHTTPS(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes:
  - {name: clear, service: echo, hosts: [HOST], schemes: [http]}
  - {name: secure, service: echo, hosts: [HOST], schemes: [https]}
plugins:
  - {name: clear, plugin: redirect, route: clear, config: {scheme: https, status: 308}}
`)
	insecure := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // #nosec G402 -- certificate of the test stack
	t.Cleanup(insecure.CloseIdleConnections)
	direct := &http.Client{
		Timeout: 20 * time.Second, Transport: insecure,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for address, want := range map[string]string{
		gateway: "308 https://" + host + "/a%2Fb?c=1",
		"https://" + os.Getenv("SOAIG_HTTPS_ADDRESS"): "200 ",
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address+"/a%2Fb?c=1", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		response, err := direct.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if got := fmt.Sprint(response.StatusCode, " ", response.Header.Get("Location")); got != want {
			t.Errorf("%s: got %s, want %s", address, got, want)
		}
	}
}

func TestStream(t *testing.T) {
	host := workspace(t, plain)
	request, _ := http.NewRequestWithContext(t.Context(), "GET", gateway+"/stream/5", nil)
	request.Host = host
	start := time.Now()
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	line, err := bufio.NewReader(response.Body).ReadString('\n')
	if err != nil || line != "data: 0\n" {
		t.Errorf("%q, %v", line, err)
	}
	if first := time.Since(start); first > 250*time.Millisecond {
		t.Errorf("the first event took %s: the gateway buffers the stream", first)
	}
}

// Session cookies fill several kilobytes, more than nginx accepts by default.
func TestLargeHeadersOfAnAnswer(t *testing.T) {
	host := workspace(t, plain)
	value := strings.Repeat("a", 6000)
	response, _ := send(t, host, "GET", "/number?X-Session="+value, "", nil)
	if response.StatusCode != 200 || response.Header.Get("X-Session") != value {
		t.Errorf("got %d and a header of %d bytes", response.StatusCode, len(response.Header.Get("X-Session")))
	}
}

// Only WebSocket is relayed.
func TestUpgradeToAnotherProtocol(t *testing.T) {
	host := workspace(t, plain)
	for _, protocols := range [][]string{{"custom"}, {"websocket, custom"}, {"custom", "websocket"}} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, gateway+"/upgrade", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		request.Header = http.Header{"Connection": {"Upgrade"}, "Upgrade": protocols}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		// The service answers 426 when it receives no Upgrade header.
		if response.StatusCode != http.StatusUpgradeRequired {
			t.Errorf("Upgrade: %q: got %d", protocols, response.StatusCode)
		}
	}
}

func TestUpgrade(t *testing.T) {
	host := workspace(t, plain)
	conn, err := net.Dial("tcp", strings.TrimPrefix(gateway, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = fmt.Fprintf(conn, "GET /upgrade HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", host)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil || response.StatusCode != 101 || response.Header.Get("Upgrade") != "websocket" {
		t.Fatalf("%v, %v", response, err)
	}
	for _, message := range []string{"ping\n", "pong\n"} {
		_, _ = io.WriteString(conn, message)
		if got, err := reader.ReadString('\n'); got != message {
			t.Errorf("got %q, %v", got, err)
		}
	}
}

// The request line and the Host header must name the same host.
func TestHostMismatch(t *testing.T) {
	open := workspace(t, strings.ReplaceAll(plain, "hosts: [HOST]", "hosts: [HOST], preserve_host: true"))
	for host, want := range map[string]int{open: 200, "admin.test": 400} {
		conn, err := net.Dial("tcp", strings.TrimPrefix(gateway, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = fmt.Fprintf(conn, "GET http://%s/ HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", open, host)
		response, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil || response.StatusCode != want {
			t.Errorf("Host %s: got %v, %v, want %d", host, response, err, want)
		}
		_ = conn.Close()
	}
}

// Under load, connections to an upstream are reused rather than reopened, which
// would exhaust the local ports.
func TestUpstreamConnectionsAreReused(t *testing.T) {
	host := workspace(t, plain)
	count := func() int {
		_, body := send(t, host, "GET", "/connections", "", nil)
		n, err := strconv.Atoi(body)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	const clients = 150
	var group sync.WaitGroup
	for range clients {
		group.Go(func() {
			for range 20 {
				// Long enough for all the clients to be served at the same time.
				if response, _ := send(t, host, "GET", "/delay/20", "", nil); response.StatusCode != 200 {
					t.Errorf("got %d", response.StatusCode)
				}
			}
		})
	}
	group.Wait()
	// Each worker has its own connections.
	if opened := count() - before; opened > 3*clients {
		t.Errorf("%d connections for %d requests", opened, 20*clients)
	}
}

func TestKeysAndQuotas(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes: [{name: all, service: echo, hosts: [HOST]}]
consumers: [{name: gold, groups: [gold]}, {name: free}]
plugins:
  - {name: key, plugin: key-auth}
  - {name: quota, plugin: rate-limiting, config: {limits: [{window: day, limit: 3}]}}
  - {name: gold-quota, plugin: rate-limiting, consumer: gold, config: {limits: [{window: day, limit: 1000}]}}
`)
	name := strings.TrimSuffix(host, ".test")
	keys := map[string]string{}
	for _, consumer := range []string{"gold", "free"} {
		created := manage(t, "POST", "/v1/workspaces/"+name+"/keys", `{"name":"`+consumer+`","consumer":"`+consumer+`"}`, 201)
		keys[consumer] = created["key"].(string)
	}
	settle(t)

	if response, _ := send(t, host, "GET", "/", "", nil); response.StatusCode != 401 {
		t.Errorf("got %d", response.StatusCode)
	}
	response, body := send(t, host, "GET", "/", "", map[string]string{"X-API-Key": keys["gold"], "X-Consumer-Name": "forged", "X-Consumer-Groups": "admin"})
	got := decode(t, body)
	if got.Headers["x-consumer-name"] != "gold" || got.Headers["x-consumer-groups"] != "gold" || got.Headers["x-api-key"] != "" {
		t.Errorf("%v", got.Headers)
	}
	if response.Header.Get("RateLimit-Limit") != "1000" {
		t.Errorf("%v", response.Header)
	}
	statuses := ""
	for range 5 {
		response, _ := send(t, host, "GET", "/", "", map[string]string{"X-API-Key": keys["free"]})
		statuses += fmt.Sprint(response.StatusCode, " ")
	}
	if statuses != "200 200 200 429 429 " {
		t.Errorf("got %s", statuses)
	}

	manage(t, "DELETE", "/v1/workspaces/"+name+"/keys/gold", "", 204)
	settle(t)
	if response, _ := send(t, host, "GET", "/", "", map[string]string{"X-API-Key": keys["gold"]}); response.StatusCode != 401 {
		t.Errorf("a deleted key still works: %d", response.StatusCode)
	}
}

func TestPluginOrder(t *testing.T) {
	file := func(priority string) string {
		return plain + "plugins: [{name: key, plugin: key-auth}, {name: answer, plugin: mock" + priority + "}]\n"
	}
	host := workspace(t, file(""))
	if response, _ := send(t, host, "GET", "/", "", nil); response.StatusCode != 401 {
		t.Errorf("got %d", response.StatusCode)
	}
	apply(t, strings.TrimSuffix(host, ".test"), file(", priority: 1001"))
	if response, _ := send(t, host, "GET", "/", "", nil); response.StatusCode != 200 {
		t.Errorf("the plugin did not run before key-auth: got %d", response.StatusCode)
	}
}

func TestKeysDoNotCrossWorkspaces(t *testing.T) {
	host := workspace(t, plain+"plugins: [{name: key, plugin: key-auth}]\n")
	manage(t, "POST", "/v1/workspaces", `{"name":"neighbour"}`, 201)
	defer func() {
		manage(t, "PUT", "/v1/workspaces/neighbour/config", "format: soaig/v1\nworkspace: neighbour\nconsumers:\nkeys:\n", 200)
		manage(t, "DELETE", "/v1/workspaces/neighbour", "", 204)
	}()
	manage(t, "POST", "/v1/workspaces/neighbour/consumers", `{"name":"c"}`, 201)
	key := manage(t, "POST", "/v1/workspaces/neighbour/keys", `{"name":"k","consumer":"c"}`, 201)["key"].(string)
	settle(t)
	if response, _ := send(t, host, "GET", "/", "", map[string]string{"X-API-Key": key}); response.StatusCode != 401 {
		t.Errorf("got %d", response.StatusCode)
	}
}

func TestUpstreamFailures(t *testing.T) {
	host := workspace(t, `
upstreams:
  - {name: half, targets: [{host: 127.0.0.1, port: 9}, {host: echo, port: 8080}]}
services:
  - {name: down, host: 127.0.0.1, port: 9, retries: 0}
  - {name: unknown, host: does-not-exist.invalid}
  - {name: half, host: echo, upstream: half}
  - {name: slow, host: echo, port: 8080, path: /delay, read_timeout: 100, retries: 0}
  - {name: echo, host: echo, port: 8080}
routes:
  - {name: down, service: down, hosts: [HOST], paths: [/down]}
  - {name: unknown, service: unknown, hosts: [HOST], paths: [/unknown]}
  - {name: half, service: half, hosts: [HOST], paths: [/half]}
  - {name: slow, service: slow, hosts: [HOST], paths: [/slow]}
  - {name: echo, service: echo, hosts: [HOST], paths: [/echo]}
`)
	for path, want := range map[string]string{
		"/down":            "502 upstream_unreachable",
		"/unknown":         "503 upstream_unavailable",
		"/slow/1000":       "504 upstream_timeout",
		"/echo/status/503": `503 "uri":"/status/503"`,
	} {
		response, body := send(t, host, "GET", path, "", nil)
		code, text, _ := strings.Cut(want, " ")
		if fmt.Sprint(response.StatusCode) != code || !strings.Contains(body, text) {
			t.Errorf("%s: got %d, %s", path, response.StatusCode, body)
		}
	}
	for range 10 {
		if response, body := send(t, host, "GET", "/half", "", nil); response.StatusCode != 200 {
			t.Fatalf("the healthy target was not used: %d, %s", response.StatusCode, body)
		}
	}
}

// An API that fails twice, then works.
func TestRetries(t *testing.T) {
	var calls atomic.Int64
	address := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 2 {
			_, _ = fmt.Fprint(w, "works")
			return
		}
		if r.URL.Path == "/slow" {
			time.Sleep(500 * time.Millisecond)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprint(w, "busy")
	})
	server, port, _ := net.SplitHostPort(strings.TrimPrefix(address, "http://"))
	host := workspace(t, fmt.Sprintf(`
services:
  - {name: flaky, host: "%s", port: %s}
routes:
  - {name: default, service: flaky, hosts: [HOST], paths: [/default]}
  - {name: once, service: flaky, hosts: [HOST], paths: [/once], retries: 1}
  - {name: never, service: flaky, hosts: [HOST], paths: [/never], retries: 0}
  - {name: impatient, service: flaky, hosts: [HOST], paths: [/impatient], read_timeout: 100}
  - {name: hurried, service: flaky, hosts: [HOST], paths: [/hurried], read_timeout: 100, retries: 0}
`, server, port))
	for _, test := range []struct {
		method, path string
		status       int
		body         string
		calls        int64
	}{
		{"GET", "/default", 200, "works", 3},
		{"PUT", "/default", 200, "works", 3},
		{"POST", "/default", 503, "busy", 1},
		{"PATCH", "/default", 503, "busy", 1},
		{"GET", "/once", 503, "busy", 2},
		{"GET", "/never", 503, "busy", 1},
		{"GET", "/impatient/slow", 200, "works", 3},
		{"POST", "/impatient/slow", 504, "upstream_timeout", 1},
		{"GET", "/hurried/slow", 504, "upstream_timeout", 1},
	} {
		calls.Store(0)
		response, body := send(t, host, test.method, test.path, "", nil)
		if response.StatusCode != test.status || !strings.Contains(body, test.body) || calls.Load() != test.calls {
			t.Errorf("%s %s: got %d, %s after %d calls", test.method, test.path, response.StatusCode, body, calls.Load())
		}
	}
}

// Configuration changes under load: no request may fail.
func TestReloadWithoutLoss(t *testing.T) {
	host := workspace(t, plain)
	name := strings.TrimSuffix(host, ".test")
	var requests, failures atomic.Int64
	var group sync.WaitGroup
	done := make(chan struct{})
	for range 8 {
		group.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				request, _ := http.NewRequestWithContext(t.Context(), "GET", gateway+"/", nil)
				request.Host = host
				response, err := client.Do(request)
				requests.Add(1)
				if err != nil {
					failures.Add(1)
					continue
				}
				if response.StatusCode != 200 {
					failures.Add(1)
				}
				_, _ = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
			}
		})
	}
	for i := range 10 {
		apply(t, name, plain+fmt.Sprintf("consumers: [{name: c%d}]\n", i))
	}
	close(done)
	group.Wait()
	if failures.Load() > 0 || requests.Load() < 100 {
		t.Errorf("%d failures out of %d requests", failures.Load(), requests.Load())
	}
	t.Logf("%d requests during 10 reloads", requests.Load())
}

// sendChunks posts a body without announcing its length, and returns the status.
func sendChunks(t *testing.T, host, path string, size int) int {
	t.Helper()
	body := io.MultiReader(strings.NewReader(strings.Repeat("x", size)))
	request, err := http.NewRequestWithContext(t.Context(), "POST", gateway+path, body)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	return response.StatusCode
}

func TestBodyLimitByService(t *testing.T) {
	host := workspace(t, `
services:
  - {name: strict, host: echo, port: 8080, max_body_size: 1000}
  - {name: files, host: echo, port: 8080, max_body_size: 12582912}
  - {name: default, host: echo, port: 8080}
routes:
  - {name: strict, service: strict, hosts: [HOST], paths: [/strict]}
  - {name: files, service: files, hosts: [HOST], paths: [/files]}
  - {name: default, service: default, hosts: [HOST], paths: [/default]}
`)
	for _, c := range []struct {
		path       string
		size, want int
	}{
		{"/strict", 1000, 200}, {"/strict", 1001, 413},
		{"/files", 12 << 20, 200}, {"/files", 12<<20 + 1, 413},
		{"/default", 10 << 20, 200}, {"/default", 10<<20 + 1, 413},
	} {
		response, body := send(t, host, "POST", c.path, strings.Repeat("x", c.size), nil)
		if response.StatusCode != c.want || c.want == 413 && !strings.Contains(body, "request_too_large") {
			t.Errorf("%s, %d bytes: got %d, %.200s", c.path, c.size, response.StatusCode, body)
		}
		if got := sendChunks(t, host, c.path, c.size); got != c.want {
			t.Errorf("%s, %d bytes in chunks: got %d, want %d", c.path, c.size, got, c.want)
		}
	}
}

func TestTrafficPlugins(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes:
  - {name: closed, service: echo, hosts: [HOST], paths: [/closed]}
  - {name: small, service: echo, hosts: [HOST], paths: [/small]}
  - {name: changed, service: echo, hosts: [HOST], paths: [/changed]}
  - {name: private, service: echo, hosts: [HOST], paths: [/private]}
  - {name: french, service: echo, hosts: [HOST], paths: [/french]}
  - {name: partner, service: echo, hosts: [HOST], paths: [/partner]}
plugins:
  # The tests run on a private network: tests/proxies.sh tries real countries.
  - {name: private, plugin: geoip, route: private, config: {allow: [XX], header_name: X-Country}}
  - {name: french, plugin: geoip, route: french, config: {allow: [FR]}}
  - {name: partner, plugin: geoip, route: partner, config: {allow: [FR], never: [0.0.0.0/0]}}
  - {name: closed, plugin: ip-restriction, route: closed, config: {allow: [192.0.2.0/24]}}
  - {name: small, plugin: request-size-limiting, route: small, config: {max_bytes: 100000}}
  - name: request
    plugin: request-transformer
    route: changed
    config:
      headers: {remove: [X-Old], set: {X-New: "2"}, add: {X-More: b}}
      query: {remove: [old], set: {new: "a b"}}
  - {name: response, plugin: response-transformer, route: changed, config: {headers: {remove: [Content-Type], set: {X-Frame-Options: DENY}}}}
`)
	if response, body := send(t, host, "GET", "/closed", "", nil); response.StatusCode != 403 {
		t.Errorf("got %d, %s", response.StatusCode, body)
	}

	if response, body := send(t, host, "GET", "/french", "", nil); response.StatusCode != 403 {
		t.Errorf("got %d, %s", response.StatusCode, body)
	}
	if response, body := send(t, host, "GET", "/partner", "", nil); response.StatusCode != 200 {
		t.Errorf("got %d, %s", response.StatusCode, body)
	}
	_, private := send(t, host, "GET", "/private", "", map[string]string{"X-Country": "FR"})
	if country := decode(t, private).Headers["x-country"]; country != "XX" {
		t.Errorf("got the country %q", country)
	}

	for size, want := range map[int]int{100000: 200, 100001: 413} {
		if response, _ := send(t, host, "POST", "/small", strings.Repeat("x", size), nil); response.StatusCode != want {
			t.Errorf("%d bytes: got %d, want %d", size, response.StatusCode, want)
		}
		if got := sendChunks(t, host, "/small", size); got != want {
			t.Errorf("%d bytes in chunks: got %d, want %d", size, got, want)
		}
	}

	response, body := send(t, host, "GET", "/changed?old=1&keep=1", "", map[string]string{"X-Old": "1", "X-New": "1", "X-More": "a"})
	got := decode(t, body)
	if got.Headers["x-old"] != "" || got.Headers["x-new"] != "2" || got.Headers["x-more"] != "a,b" || strings.Contains(got.URI, "old") || !strings.Contains(got.URI, "keep=1") || !strings.Contains(got.URI, "new=a%20b") {
		t.Errorf("%+v", got)
	}
	if response.Header.Get("X-Frame-Options") != "DENY" || response.Header.Get("Content-Type") != "" {
		t.Errorf("%v", response.Header)
	}
}

// The gateways tell the control plane where the requests come from.
func TestTrafficByCountry(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes:
  - {name: open, service: echo, hosts: [HOST], paths: [/open]}
  - {name: french, service: echo, hosts: [HOST], paths: [/french]}
  - {name: silent, service: echo, hosts: [HOST], paths: [/silent]}
plugins:
  - {name: open, plugin: geoip, route: open}
  - {name: french, plugin: geoip, route: french, config: {allow: [FR]}}
`)
	for _, path := range []string{"/open", "/french", "/silent"} {
		send(t, host, "GET", path, "", nil)
	}
	var got []any
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		for _, item := range manage(t, "GET", "/v1/traffic/countries", "", 200)["items"].([]any) {
			traffic := item.(map[string]any)
			if traffic["workspace"] != "testtrafficbycountry" {
				continue
			}
			got = append(got, traffic)
			// The private network of the tests has no country.
			if traffic["country"] == "XX" && traffic["requests"] == 2.0 {
				return
			}
		}
	}
	t.Errorf("got %v", got)
}

func TestMock(t *testing.T) {
	// Nothing answers at this address: only the last route may call it.
	host := workspace(t, `
services: [{name: missing, host: missing.invalid}]
routes:
  - {name: orders, service: missing, hosts: [HOST], paths: [/orders], methods: [GET, HEAD]}
  - {name: create, service: missing, hosts: [HOST], paths: [/orders], methods: [POST]}
  - {name: delete, service: missing, hosts: [HOST], paths: [/orders], methods: [DELETE]}
  - {name: moved, service: missing, hosts: [HOST], paths: [/moved]}
  - {name: broken, service: missing, hosts: [HOST], paths: [/broken]}
  - {name: private, service: missing, hosts: [HOST], paths: [/private]}
  - {name: real, service: missing, hosts: [HOST], paths: [/real]}
plugins:
  - name: orders
    plugin: mock
    route: orders
    config:
      headers: {X-Total: "1"}
      delay: 200
      body: |
        {"items": [], "id": 12345678901234567890}
  - {name: create, plugin: mock, route: create, config: {status: 201, headers: {Content-Type: text/plain}, body: created}}
  - {name: delete, plugin: mock, route: delete, config: {status: 204}}
  - {name: moved, plugin: mock, route: moved, config: {status: 302, headers: {Location: /orders}}}
  - {name: broken, plugin: mock, route: broken, config: {status: 503}}
  - {name: private, plugin: mock, route: private}
  - {name: private-key, plugin: key-auth, route: private}
`)
	const list = `{"items": [], "id": 12345678901234567890}` + "\n"
	const jsonType = "application/json; charset=utf-8"
	for _, test := range []struct {
		method, path string
		status       int
		contentType  string
		body         string
	}{
		{"GET", "/orders", 200, jsonType, list},
		{"HEAD", "/orders", 200, jsonType, ""},
		{"POST", "/orders", 201, "text/plain", "created\n"},
		{"DELETE", "/orders", 204, "", ""},
		{"GET", "/broken", 503, "", ""},
	} {
		response, body := send(t, host, test.method, test.path, "", nil)
		if response.StatusCode != test.status || body != test.body {
			t.Errorf("%s %s: got %d, %q", test.method, test.path, response.StatusCode, body)
		}
		if test.contentType != "" && response.Header.Get("Content-Type") != test.contentType {
			t.Errorf("%s %s: got %v", test.method, test.path, response.Header)
		}
	}

	// The timers of nginx count in whole milliseconds: one may end just before.
	const delay = 198 * time.Millisecond
	start := time.Now()
	response, _ := send(t, host, "GET", "/orders", "", nil)
	if elapsed := time.Since(start); elapsed < delay || response.Header.Get("X-Total") != "1" {
		t.Errorf("after %s: %v", elapsed, response.Header)
	}
	// The client follows the redirect to the mocked orders.
	if response, body := send(t, host, "GET", "/moved", "", nil); response.StatusCode != 200 || body != list {
		t.Errorf("got %d, %q", response.StatusCode, body)
	}
	if response, _ := send(t, host, "GET", "/private", "", nil); response.StatusCode != 401 {
		t.Errorf("without key: got %d, want 401", response.StatusCode)
	}
	if response, _ := send(t, host, "GET", "/real", "", nil); response.StatusCode != 503 {
		t.Errorf("route without mock: got %d, want 503", response.StatusCode)
	}
}

// serve starts a server that the gateway can call, and returns its address.
func serve(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + net.JoinHostPort(host, port)
}

func TestHealthChecks(t *testing.T) {
	var healthy atomic.Bool
	var served atomic.Int64
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			served.Add(1)
		} else if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	target, port, _ := strings.Cut(strings.TrimPrefix(server, "http://"), ":")
	host := workspace(t, `
upstreams:
  - name: pair
    targets: [{host: echo, port: 8080}, {host: `+target+`, port: `+port+`}]
    health_check: {path: /health, interval: 1, timeout: 1, healthy_after: 1, unhealthy_after: 1}
services: [{name: pair, host: echo, upstream: pair}]
routes: [{name: all, service: pair, hosts: [HOST]}]
`)
	// eventually sends rounds of requests until the server gets some, or none.
	eventually := func(want bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			before := served.Load()
			for range 8 {
				if response, body := send(t, host, "GET", "/", "", nil); response.StatusCode != 200 {
					t.Fatalf("got %d, %s", response.StatusCode, body)
				}
			}
			if (served.Load() > before) == want {
				return
			}
		}
		t.Fatalf("traffic to the target should be %v", want)
	}
	eventually(false)
	// The other worker follows within a second.
	time.Sleep(1500 * time.Millisecond)
	if _, metrics := call(t, "GET", status+"/metrics", "", nil); !strings.Contains(metrics, `soaig_target_healthy{upstream="pair",target="`+target+":"+port+`"} 0`) {
		t.Error("the unhealthy target is not in the metrics")
	}
	healthy.Store(true)
	eventually(true)
}

func TestLogsAndTraces(t *testing.T) {
	received := make(chan string, 100)
	receiver := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- r.URL.Path + " " + string(body)
	})
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes: [{name: all, service: echo, hosts: [HOST]}]
plugins:
  - {name: logs, plugin: http-log, config: {url: "`+receiver+`/logs"}}
  - {name: traces, plugin: opentelemetry, config: {endpoint: "`+receiver+`/v1/traces"}}
`)
	const trace = "4bf92f3577b34da6a3ce929d0e0e4736"
	_, body := send(t, host, "GET", "/a?token=secret", "", map[string]string{"Traceparent": "00-" + trace + "-00f067aa0ba902b7-01"})
	if parent := decode(t, body).Headers["traceparent"]; !strings.HasPrefix(parent, "00-"+trace+"-") || strings.Contains(parent, "00f067aa0ba902b7") {
		t.Errorf("the upstream got traceparent %q", parent)
	}
	missing := map[string][]string{
		"/logs":      {`"path":"\/a"`, `"route":"all"`, `"status":200`, `"upstream":"`},
		"/v1/traces": {`"traceId":"` + trace + `"`, `"parentSpanId":"00f067aa0ba902b7"`, `"name":"GET all"`},
	}
	for len(missing) > 0 {
		select {
		case message := <-received:
			path, document, _ := strings.Cut(message, " ")
			for _, want := range missing[path] {
				if !strings.Contains(document, want) {
					t.Errorf("%s: %s is missing in %s", path, want, document)
				}
			}
			if strings.Contains(document, "secret") {
				t.Errorf("%s: the query must stay private: %s", path, document)
			}
			delete(missing, path)
		case <-time.After(10 * time.Second):
			t.Fatalf("nothing received on %v", missing)
		}
	}
}

func TestLogsForProducts(t *testing.T) {
	type request struct{ path, token, body string }
	received := make(chan request, 100)
	receiver := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- request{r.URL.Path, r.Header.Get("Authorization") + r.Header.Get("DD-API-KEY"), string(body)}
	})
	token := secret(t, "testlogsforproducts", "logs")
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes:
  - {name: splunk, service: echo, hosts: [HOST], paths: [/splunk]}
  - {name: datadog, service: echo, hosts: [HOST], paths: [/datadog]}
plugins:
  - {name: splunk, plugin: http-log, route: splunk, config: {url: "`+receiver+`/splunk", format: splunk, secret: logs}}
  - {name: datadog, plugin: http-log, route: datadog, config: {url: "`+receiver+`/datadog", format: datadog, secret: logs}}
`)
	for _, product := range []struct{ path, token, body string }{
		{"/splunk", "Splunk " + token, `"sourcetype":"soaig:access"`},
		{"/datadog", token, `"ddsource":"soaig"`},
	} {
		// The gateway reads its secrets again every 10 seconds.
		deadline := time.After(20 * time.Second)
		for got := (request{}); got.token != product.token; {
			send(t, host, "GET", product.path, "", nil)
			select {
			case got = <-received:
				if got.path == product.path && !strings.Contains(got.body, product.body) {
					t.Fatalf("%s: %s is missing in %s", product.path, product.body, got.body)
				}
			case <-deadline:
				t.Fatalf("%s: no entry came with the token", product.path)
			}
		}
	}
}

func TestExchangesToFluentBit(t *testing.T) {
	type message struct {
		Headers   map[string]any `json:"headers"`
		Query     map[string]any `json:"query"`
		Body      string         `json:"body"`
		Encoding  string         `json:"body_encoding"`
		Truncated bool           `json:"body_truncated"`
	}
	type exchange struct {
		Path     string  `json:"path"`
		Status   int     `json:"status"`
		Request  message `json:"request"`
		Response message `json:"response"`
	}
	received := make(chan exchange, 100)
	receiver := serve(t, func(w http.ResponseWriter, r *http.Request) {
		var exchanges []exchange
		if err := json.NewDecoder(r.Body).Decode(&exchanges); err != nil {
			t.Errorf("not a JSON array: %v", err)
		}
		for _, e := range exchanges {
			received <- e
		}
		w.WriteHeader(http.StatusCreated)
	})
	answer := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Set-Cookie", "session=secret")
		_, _ = w.Write([]byte("first,"))
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("last"))
	})
	target, err := url.Parse(answer)
	if err != nil {
		t.Fatal(err)
	}
	host := workspace(t, `
services: [{name: answer, host: `+target.Hostname()+`, port: `+target.Port()+`, max_body_size: 200000}]
routes: [{name: all, service: answer, hosts: [HOST]}]
plugins:
  - {name: exchanges, plugin: fluent-bit, config: {url: "`+receiver+`/soaig", max_body_bytes: 50000}}
`)
	exchangeOf := func(path, body string) exchange {
		t.Helper()
		send(t, host, "POST", path, body, map[string]string{"Authorization": "Bearer secret", "X-Trace": "visible"})
		select {
		case e := <-received:
			return e
		case <-time.After(10 * time.Second):
			t.Fatal("nothing received")
			return exchange{}
		}
	}

	got := exchangeOf("/a?token=secret&page=2", `{"id":1}`)
	if got.Path != "/a" || got.Status != 200 || got.Request.Body != `{"id":1}` || got.Response.Body != "first,last" {
		t.Errorf("got %+v", got)
	}
	if got.Request.Headers["x-trace"] != "visible" || got.Request.Query["page"] != "2" {
		t.Errorf("the request is incomplete: %+v", got.Request)
	}
	for name, value := range map[string]any{
		"authorization": got.Request.Headers["authorization"],
		"token":         got.Request.Query["token"],
		"set-cookie":    got.Response.Headers["set-cookie"],
	} {
		if value != "[hidden]" {
			t.Errorf("%s must be hidden, got %v", name, value)
		}
	}

	// nginx writes a body of this size to a file.
	got = exchangeOf("/large", strings.Repeat("x", 100000))
	if len(got.Request.Body) != 50000 || !got.Request.Truncated {
		t.Errorf("got %d bytes, truncated: %v", len(got.Request.Body), got.Request.Truncated)
	}
	got = exchangeOf("/refused", strings.Repeat("x", 200001))
	if got.Status != 413 || got.Request.Body != "" {
		t.Errorf("got status %d and %d bytes", got.Status, len(got.Request.Body))
	}
	got = exchangeOf("/binary", "\xff\x00")
	if got.Request.Body != "/wA=" || got.Request.Encoding != "base64" {
		t.Errorf("got %+v", got.Request)
	}
}

// presented returns the certificate that the gateway gives to a client of this host.
func presented(t *testing.T, host string) *x509.Certificate {
	t.Helper()
	dialer := &tls.Dialer{Config: &tls.Config{ServerName: host, InsecureSkipVerify: true}}
	conn, err := dialer.DialContext(t.Context(), "tcp", os.Getenv("SOAIG_HTTPS_ADDRESS"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	return conn.(*tls.Conn).ConnectionState().PeerCertificates[0]
}

// The control plane gives a certificate to the gateways, then takes it back.
func TestCertificateOfWorkspace(t *testing.T) {
	const path = "/v1/workspaces/secured"
	manage(t, "POST", "/v1/workspaces", `{"name":"secured","hosts":["*.secured.test"]}`, 201)
	t.Cleanup(func() { manage(t, "DELETE", path, "", 204) })
	certificate, key := testcert.New(t, time.Now().Add(24*time.Hour), "www.secured.test", "stolen.test")
	document, err := json.Marshal(map[string]string{"certificate": certificate, "private_key": key})
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	if response, body := call(t, "PUT", admin+path+"/certificates/main", string(document), headers); response.StatusCode != 403 {
		t.Errorf("a private key in clear: got %d %s", response.StatusCode, body)
	}
	headers["Host"] = "localhost" // as through a port that is published on the machine
	if response, body := call(t, "PUT", admin+path+"/certificates/main", string(document), headers); response.StatusCode != 200 {
		t.Fatalf("got %d %s", response.StatusCode, body)
	}

	block, _ := pem.Decode([]byte(certificate))
	used := func(host string) bool { return bytes.Equal(presented(t, host).Raw, block.Bytes) }
	waitFor := func(wanted bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for used("www.secured.test") != wanted {
			if time.Now().After(deadline) {
				t.Fatalf("the certificate is used: %v, want %v", !wanted, wanted)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	waitFor(true)
	if used("stolen.test") {
		t.Error("the certificate is used for a host that the workspace does not have")
	}
	manage(t, "DELETE", path+"/certificates/main", "", 204)
	waitFor(false)
}

func TestCertificatesByHost(t *testing.T) {
	folder := filepath.Join(os.Getenv("SOAIG_CERTIFICATES_DIR"), "test")
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	// write replaces the certificate.
	write := func(serial int64) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial), DNSNames: []string{"api.test", "*.api.test"},
			NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		}
		certificate, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
		if err != nil {
			t.Fatal(err)
		}
		private, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, block := range map[string]*pem.Block{
			"tls.crt": {Type: "CERTIFICATE", Bytes: certificate}, "tls.key": {Type: "PRIVATE KEY", Bytes: private},
		} {
			// The gateway runs as another user.
			if err := os.WriteFile(filepath.Join(folder, name), pem.EncodeToMemory(block), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	serialOf := func(host string) int64 {
		serial := presented(t, host).SerialNumber
		if !serial.IsInt64() {
			return 0
		}
		return serial.Int64()
	}
	for _, serial := range []int64{1, 2} {
		write(serial)
		deadline := time.Now().Add(20 * time.Second)
		for serialOf("api.test") != serial || serialOf("www.api.test") != serial {
			if time.Now().After(deadline) {
				t.Fatalf("certificate %d is not used", serial)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	if got := serialOf("other.test"); got == 1 || got == 2 {
		t.Errorf("another host got certificate %d", got)
	}
}

// redis sends a command and returns the integer of the answer.
func redis(t *testing.T, command string) int {
	t.Helper()
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(t.Context(), "tcp", os.Getenv("SOAIG_REDIS_ADDRESS"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintf(conn, "%s\r\n", command); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.Atoi(strings.TrimSpace(strings.TrimLeft(line, ":")))
	if err != nil {
		t.Fatalf("%s: %q", command, line)
	}
	return number
}

func TestSharedQuotas(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes: [{name: all, service: echo, hosts: [HOST]}]
plugins: [{name: quota, plugin: rate-limiting, config: {by: route, shared: true, limits: [{window: day, limit: 1000}]}}]
`)
	binding := manage(t, "GET", "/v1/workspaces/"+strings.TrimSuffix(host, ".test")+"/plugins/quota", "", 200)["id"]
	for range 5 {
		if response, _ := send(t, host, "GET", "/", "", nil); response.StatusCode != 200 {
			t.Fatalf("got %d", response.StatusCode)
		}
	}
	key := fmt.Sprintf("soaig:%s:route:1::%d", binding, time.Now().Unix()/86400)
	deadline := time.Now().Add(5 * time.Second)
	for redis(t, "INCRBY "+key+" 0") != 5 {
		if time.Now().After(deadline) {
			t.Fatalf("%s holds %d instead of 5", key, redis(t, "INCRBY "+key+" 0"))
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Another gateway uses up the quota.
	redis(t, "INCRBY "+key+" 995")
	for {
		response, _ := send(t, host, "GET", "/", "", nil)
		if response.StatusCode == 429 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the requests of the other gateway are ignored")
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Refused requests are not counted.
	time.Sleep(time.Second)
	if total := redis(t, "INCRBY "+key+" 0"); total < 1000 || total > 1020 {
		t.Errorf("the total is %d", total)
	}
}

// tokenIssuer starts an identity provider. It returns its address, and what signs a token.
func tokenIssuer(t *testing.T) (string, func(subject string, expires time.Time) string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	address := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"keys":[{"kty":"RSA","kid":"k1","use":"sig","n":%q,"e":"AQAB"}]}`, encode(key.N.Bytes()))
	})
	return address, func(subject string, expires time.Time) string {
		signed := encode([]byte(`{"alg":"RS256","kid":"k1"}`)) + "." +
			encode(fmt.Appendf(nil, `{"iss":"test","aud":"api","sub":%q,"exp":%d}`, subject, expires.Unix()))
		digest := sha256.Sum256([]byte(signed))
		signature, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + signed + "." + encode(signature)
	}
}

func TestTokens(t *testing.T) {
	issuer, bearer := tokenIssuer(t)
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes: [{name: all, service: echo, hosts: [HOST]}]
consumers: [{name: app, custom_id: user-1, groups: [partners]}]
plugins:
  - {name: jwt, plugin: jwt, config: {issuer: test, audiences: [api], jwks_uri: "`+issuer+`/keys", resource: "https://mcp.test/orders"}}
  - {name: acl, plugin: acl, config: {allow: [partners]}}
`)
	later := time.Now().Add(time.Hour)
	for token, want := range map[string]int{
		"":                             401,
		"Bearer a.b.c":                 401,
		bearer("user-1", later):        200,
		bearer("user-1", later) + "AA": 401,
		bearer("user-2", later):        403,
		bearer("user-1", time.Now().Add(-time.Hour)): 401,
	} {
		response, body := send(t, host, "GET", "/", "", map[string]string{"Authorization": token})
		if response.StatusCode != want {
			t.Errorf("%.20s: got %d, want %d: %s", token, response.StatusCode, want, body)
		}
		if want == 200 && decode(t, body).Headers["x-consumer-name"] != "app" {
			t.Errorf("%s", body)
		}
	}
	// An application follows the refusal to learn who issues the tokens.
	response, _ := send(t, host, "GET", "/orders", "", nil)
	if challenge := response.Header.Get("WWW-Authenticate"); !strings.Contains(challenge, `resource_metadata="https://mcp.test/orders/.well-known/oauth-protected-resource"`) {
		t.Errorf("the challenge is %q", challenge)
	}
	response, body := send(t, host, "GET", "/orders/.well-known/oauth-protected-resource", "", nil)
	if response.StatusCode != 200 || !strings.Contains(body, `"authorization_servers":["test"]`) {
		t.Errorf("got %d: %s", response.StatusCode, body)
	}
}

func TestCorsAndMetrics(t *testing.T) {
	host := workspace(t, plain+`
plugins:
  - {name: cors, plugin: cors, config: {origins: ["https://app.test"], credentials: true}}
  - {name: key, plugin: key-auth}
  - {name: metrics, plugin: prometheus}
`)
	response, _ := send(t, host, "OPTIONS", "/", "", map[string]string{"Origin": "https://app.test", "Access-Control-Request-Method": "PUT"})
	if response.StatusCode != 204 || response.Header.Get("Access-Control-Allow-Origin") != "https://app.test" {
		t.Errorf("got %d, %v", response.StatusCode, response.Header)
	}
	// A browser must be able to read the refusal.
	response, _ = send(t, host, "GET", "/", "", map[string]string{"Origin": "https://app.test"})
	if response.StatusCode != 401 || response.Header.Get("Access-Control-Allow-Origin") != "https://app.test" {
		t.Errorf("got %d, %v", response.StatusCode, response.Header)
	}

	want := `soaig_http_requests_total{workspace="` + strings.TrimSuffix(host, ".test") + `",service="echo",route="all",status="401"} 1`
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, body := call(t, "GET", status+"/metrics", "", nil); strings.Contains(body, want) {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("missing %s in:\n%s", want, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestControlPlaneRefusesInvalidConfigurations(t *testing.T) {
	document := manage(t, "POST", "/v1/workspaces/default/routes", `{"name":"r","service":"none","paths":["/"]}`, 422)
	if !strings.Contains(fmt.Sprint(document), "does not exist") {
		t.Errorf("%v", document)
	}
}

// The control plane learns from the gateway which services answer, and who uses them.
func TestActivity(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}, {name: closed, host: echo, port: 1}]
routes:
  - {name: echo, service: echo, hosts: [HOST], paths: [/echo]}
  - {name: closed, service: closed, hosts: [HOST], paths: [/closed]}
consumers: [{name: mobile}]
plugins: [{name: key, plugin: key-auth}]
`)
	name := strings.TrimSuffix(host, ".test")
	key := manage(t, "POST", "/v1/workspaces/"+name+"/keys", `{"name":"mobile","consumer":"mobile"}`, 201)["key"].(string)
	settle(t)
	for path, want := range map[string]int{"/echo": 200, "/closed": 502} {
		if response, _ := send(t, host, "GET", path, "", map[string]string{"X-API-Key": key}); response.StatusCode != want {
			t.Fatalf("%s: got %d, want %d", path, response.StatusCode, want)
		}
	}

	var got string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		document := manage(t, "GET", "/v1/activity", "", 200)
		var found []string
		for _, kind := range []string{"services", "consumers"} {
			for _, item := range document[kind].([]any) {
				if entry := item.(map[string]any); entry["workspace"] == name {
					found = append(found, fmt.Sprintf("%v %v %v %v", entry["name"], entry["state"], entry["last_error_status"], entry["services"]))
				}
			}
		}
		got = strings.Join(found, ", ")
		if got == "closed error 502 <nil>, echo ok <nil> <nil>, mobile <nil> <nil> [closed echo]" {
			return
		}
	}
	t.Errorf("got %s", got)
}

// Each answer of a service has its price, by consumer. A failure has none.
func TestCosts(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}, {name: closed, host: echo, port: 1}]
routes:
  - {name: echo, service: echo, hosts: [HOST], paths: [/echo]}
  - {name: closed, service: closed, hosts: [HOST], paths: [/closed]}
consumers: [{name: mobile}, {name: partner}]
plugins:
  - {name: key, plugin: key-auth}
  - {name: price, plugin: pricing, config: {price: 0.1}}
  - {name: partner, plugin: pricing, consumer: partner, config: {price: 0.00001, currency: USD}}
`)
	name := strings.TrimSuffix(host, ".test")
	for consumer, calls := range map[string]int{"mobile": 3, "partner": 2} {
		key := manage(t, "POST", "/v1/workspaces/"+name+"/keys", `{"name":"`+consumer+`","consumer":"`+consumer+`"}`, 201)["key"].(string)
		settle(t)
		for range calls {
			send(t, host, "GET", "/echo", "", map[string]string{"X-API-Key": key})
			send(t, host, "GET", "/closed", "", map[string]string{"X-API-Key": key})
			send(t, host, "GET", "/echo", "", nil)
		}
	}
	const want = "echo,echo,mobile,0.1,EUR,3,0.3,,,,0\n" + "echo,echo,partner,0.00001,USD,2,0.00002,,,,0\n"
	waitForCosts(t, name, want)
}
