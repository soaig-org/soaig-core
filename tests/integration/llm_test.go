//go:build integration

package integration

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// secret gives a random secret to a workspace of the gateway, and returns it.
func secret(t *testing.T, workspace, name string) string {
	t.Helper()
	folder := filepath.Join(os.Getenv("SOAIG_SECRETS_DIR"), workspace)
	if err := os.MkdirAll(folder, 0o755); err != nil { // #nosec G301 -- the gateway is another user
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	value := rand.Text()
	if err := os.WriteFile(filepath.Join(folder, name), []byte(value+"\n"), 0o644); err != nil { // #nosec G306 -- the same
		t.Fatal(err)
	}
	return value
}

// received finds the request that a false model puts in the text of its answer.
func received(t *testing.T, answer string) (headers map[string]string, body string) {
	t.Helper()
	text := regexp.MustCompile(`"(?:content|text)":("\{(?:[^"\\]|\\.)*")`).FindStringSubmatch(answer)
	if text == nil {
		t.Fatalf("no text in %s", answer)
	}
	var document string
	var request struct {
		Headers map[string]string
		Body    string
	}
	if err := json.Unmarshal([]byte(text[1]), &document); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(document), &request); err != nil {
		t.Fatal(err)
	}
	return request.Headers, request.Body
}

const models = `
services: [{name: llm, host: echo, port: 8080, path: /llm/v1}]
routes:
  - {name: openai, service: llm, hosts: [HOST], paths: [/openai]}
  - {name: anthropic, service: llm, hosts: [HOST], paths: [/anthropic]}
consumers: [{name: ann}, {name: bob}]
plugins:
  - {name: key, plugin: key-auth, config: {header_names: [Authorization, X-API-Key]}}
  - {name: metrics, plugin: prometheus, config: {per_consumer: true}}
  - {name: openai, plugin: llm-proxy, route: openai, config: {format: openai, secret: provider, aliases: {fast: small-1}}}
  - {name: anthropic, plugin: llm-proxy, route: anthropic, config: {format: anthropic, secret: provider}}
  - {name: guard, plugin: agent-guard, service: llm, config: {max_repeats: 2, max_calls: 1}}
  - name: budget
    plugin: token-budget
    service: llm
    config: {budgets: [{window: month, tokens: 250}], weights: {cached_input: 0.5}, expected_output: 0}
`

func TestModels(t *testing.T) {
	providerKey := secret(t, "testmodels", "provider")
	host := workspace(t, models)
	keys := map[string]string{}
	for _, consumer := range []string{"ann", "bob"} {
		created := manage(t, "POST", "/v1/workspaces/testmodels/keys", `{"name":"`+consumer+`","consumer":"`+consumer+`"}`, 201)
		keys[consumer] = created["key"].(string)
	}
	settle(t)
	ask := func(consumer, path, body, session string) (*http.Response, string) {
		return send(t, host, "POST", path, body, map[string]string{"Authorization": "Bearer " + keys[consumer], "X-Session-ID": session})
	}

	// The gateway reads its secrets again every 10 seconds.
	deadline := time.Now().Add(20 * time.Second)
	response, body := ask("ann", "/openai/chat/completions", `{"tools":[],"model":"fast","stream":true}`, "")
	for response.StatusCode == http.StatusServiceUnavailable && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		response, body = ask("ann", "/openai/chat/completions", `{"tools":[],"model":"fast","stream":true}`, "")
	}
	headers, sent := received(t, body)
	if headers["Authorization"] != "Bearer "+providerKey {
		t.Errorf("the provider received %v", headers)
	}
	for _, name := range []string{"X-Forwarded-For", "X-Real-Ip", "X-Consumer-Id", "X-Consumer-Name"} {
		if value, found := headers[name]; found {
			t.Errorf("the provider received %s: %s", name, value)
		}
	}
	if want := `{"stream_options":{"include_usage":true},"tools":[],"model":"small-1","stream":true}`; sent != want {
		t.Errorf("the provider received %s", sent)
	}
	if strings.Contains(body, "prompt_tokens") || !strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Errorf("the client received %s", body)
	}

	// Each call counts 60 new tokens, 40 cached ones for half and 10 written: 90.
	for _, path := range []string{"/anthropic/messages", "/openai/chat/completions"} {
		if response, body := ask("ann", path, `{"model":"large-1","stream":true}`, ""); response.StatusCode != http.StatusOK {
			t.Fatalf("%s: got %d %s", path, response.StatusCode, body)
		} else if headers, _ := received(t, body); path == "/anthropic/messages" && headers["X-Api-Key"] != providerKey {
			t.Errorf("the provider received %v", headers)
		}
	}
	response, body = ask("ann", "/anthropic/messages", `{"model":"large-1"}`, "")
	if response.StatusCode != http.StatusTooManyRequests || !strings.Contains(body, "token_budget_exceeded") || response.Header.Get("X-Should-Retry") != "false" {
		t.Errorf("got %d %s", response.StatusCode, body)
	}

	response, body = send(t, host, "GET", "/openai/token-budget", "", map[string]string{"Authorization": "Bearer " + keys["ann"]})
	if response.StatusCode != http.StatusOK || !strings.Contains(body, `"used":270`) || !strings.Contains(body, `"remaining":0`) {
		t.Errorf("got %d %s", response.StatusCode, body)
	}

	// The budget of ann is not the one of bob, whose session is short.
	for _, want := range []int{http.StatusOK, http.StatusTooManyRequests} {
		if response, body := ask("bob", "/openai/chat/completions", `{"model":"large-1"}`, "s1"); response.StatusCode != want {
			t.Errorf("got %d %s, want %d", response.StatusCode, body, want)
		}
	}
	toolCall := `{"role":"assistant","content":[{"type":"tool_use","id":"1","name":"search","input":{"q":"x"}}]}`
	response, body = ask("bob", "/anthropic/messages", `{"model":"large-1","messages":[`+toolCall+`,`+toolCall+`]}`, "")
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(body, "agent_loop_detected") {
		t.Errorf("got %d %s", response.StatusCode, body)
	}
	if response, body := send(t, host, "GET", "/openai/files", "", map[string]string{"X-API-Key": keys["bob"]}); response.StatusCode != http.StatusNotFound {
		t.Errorf("got %d %s", response.StatusCode, body)
	}

	waitForMetrics(t, `soaig_llm_tokens_total{workspace="testmodels",service="llm",route="anthropic",consumer="ann",model="large-1",type="cached_input"} 40`)
}

// waitForMetrics waits until the gateway has counted what the test sent.
func waitForMetrics(t *testing.T, lines ...string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, want := range lines {
		for {
			_, body := call(t, "GET", status+"/metrics", "", nil)
			if strings.Contains(body, want) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("missing %s in:\n%s", want, body)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// The gateways tell the control plane what each consumer used.
func TestTokenBudgets(t *testing.T) {
	host := workspace(t, `
services: [{name: llm, host: echo, port: 8080, path: /llm/v1}]
routes: [{name: all, service: llm, hosts: [HOST]}]
consumers: [{name: ann}]
plugins:
  - {name: key, plugin: key-auth, config: {header_names: [Authorization]}}
  - {name: llm, plugin: llm-proxy, service: llm, config: {format: openai}}
  - {name: budget, plugin: token-budget, service: llm, config: {budgets: [{window: day, tokens: 1000}], shared: true}}
`)
	created := manage(t, "POST", "/v1/workspaces/testtokenbudgets/keys", `{"name":"ann","consumer":"ann"}`, 201)
	settle(t)
	response, body := send(t, host, "POST", "/chat/completions", `{"model":"small-1"}`, map[string]string{"Authorization": "Bearer " + created["key"].(string)})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("got %d %s", response.StatusCode, body)
	}
	var got []any
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		got = manage(t, "GET", "/v1/token-budgets?workspace=testtokenbudgets&consumer=ann", "", 200)["items"].([]any)
		if len(got) != 1 {
			continue
		}
		budget := got[0].(map[string]any)
		used, remaining := budget["used"].(float64), budget["remaining"].(float64)
		if used > 0 && used+remaining == 1000 && budget["shared"] == true {
			return
		}
	}
	t.Errorf("got %v", got)
}

// An agent often sends more than the 16 KB that nginx keeps in memory by default.
func TestLargePrompt(t *testing.T) {
	host := workspace(t, `
services: [{name: llm, host: echo, port: 8080, path: /llm/v1}]
routes: [{name: all, service: llm, hosts: [HOST]}]
plugins: [{name: llm, plugin: llm-proxy, service: llm, config: {format: openai, aliases: {fast: small-1}}}]
`)
	for _, size := range []int{100, 100 << 10, 3 << 20} {
		text := strings.Repeat("a", size)
		response, body := send(t, host, "POST", "/chat/completions", `{"messages":["`+text+`"],"model":"fast"}`, nil)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%d bytes: got %d %.200s", size, response.StatusCode, body)
		}
		if _, sent := received(t, body); sent != `{"messages":["`+text+`"],"model":"small-1"}` {
			t.Errorf("%d bytes: the provider received %.200s", size, sent)
		}
	}
}

const providers = `
services:
  - {name: overloaded, host: echo, port: 8080, path: /status/529}
  - {name: refusing, host: echo, port: 8080, path: /status/401}
  - {name: closed, host: echo, port: 1}
  - {name: slow, host: echo, port: 8080, path: /delay/3000, read_timeout: 200, write_timeout: 200}
  - {name: strict, host: echo, port: 8080, path: /status/400}
  - {name: down, host: echo, port: 8080, path: /status/503}
  - {name: unknown, host: does-not-exist.invalid}
  - {name: "off", host: echo, port: 8080, path: /status/400, enabled: false}
  - {name: works, host: echo, port: 8080, path: /llm/v1}
routes:
  - {name: chain, service: overloaded, hosts: [HOST], paths: [/chain]}
  - {name: unknown, service: unknown, hosts: [HOST], paths: [/unknown]}
  - {name: strict, service: strict, hosts: [HOST], paths: [/strict]}
  - {name: broken, service: closed, hosts: [HOST], paths: [/broken]}
plugins:
  - {name: metrics, plugin: prometheus}
  - {name: account, plugin: upstream-auth, route: chain, config: {secret: account, header_name: X-Account}}
  - name: chain
    plugin: llm-proxy
    route: chain
    config:
      format: openai
      fallbacks: [{service: refusing}, {service: closed}, {service: slow}, {service: works, models: {large-1: small-2}}]
  - {name: unknown, plugin: llm-proxy, route: unknown, config: {format: anthropic, fallbacks: [{service: "off"}, {service: works}]}}
  - {name: strict, plugin: llm-proxy, route: strict, config: {format: openai, fallbacks: [{service: works}]}}
  - {name: broken, plugin: llm-proxy, route: broken, config: {format: openai, fallbacks: [{service: down}]}}
  - {name: budget, plugin: token-budget, route: chain, config: {budgets: [{window: day, tokens: 100000}], expected_output: 0}}
`

func TestFallbacks(t *testing.T) {
	secret(t, "testfallbacks", "account")
	host := workspace(t, providers)
	settle(t)
	// The gateway reads its secrets again every 10 seconds.
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		if response, _ := send(t, host, "GET", "/chain/models", "", nil); response.StatusCode != http.StatusServiceUnavailable {
			break
		}
	}

	// Four providers fail, each in its way, before the last one answers.
	for _, size := range []int{10, 3 << 20} {
		text := strings.Repeat("a", size)
		response, body := send(t, host, "POST", "/chain/chat/completions?a=b", `{"messages":["`+text+`"],"model":"large-1","stream":true}`, nil)
		if response.StatusCode != http.StatusOK || !strings.HasSuffix(body, "data: [DONE]\n\n") || strings.Contains(body, "prompt_tokens") {
			t.Fatalf("got %d %.300s", response.StatusCode, body)
		}
		if name := response.Header.Get("WWW-Authenticate"); name != "" {
			t.Errorf("the client received the challenge %s", name)
		}
		headers, sent := received(t, body)
		if want := `{"stream_options":{"include_usage":true},"messages":["` + text + `"],"model":"small-2","stream":true}`; sent != want {
			t.Errorf("the last provider received %.200s", sent)
		}
		for _, name := range []string{"X-Forwarded-For", "X-Account"} {
			if value, found := headers[name]; found {
				t.Errorf("the last provider received %s: %s", name, value)
			}
		}
	}
	if _, body := send(t, host, "GET", "/chain/token-budget", "", nil); !strings.Contains(body, `"used":220`) {
		t.Errorf("got %s", body)
	}

	for path, want := range map[string]int{
		"/unknown/messages":        http.StatusOK,                 // the first has no address
		"/strict/chat/completions": http.StatusBadRequest,         // the request is wrong for every provider
		"/broken/chat/completions": http.StatusServiceUnavailable, // the answer of the last one
	} {
		response, body := send(t, host, "POST", path, `{"model":"large-1"}`, nil)
		if response.StatusCode != want || want == http.StatusServiceUnavailable && !strings.Contains(body, `"uri":"/status/503/chat/completions"`) {
			t.Errorf("%s: got %d %s", path, response.StatusCode, body)
		}
	}

	waitForMetrics(t,
		`soaig_http_fallbacks_total{workspace="testfallbacks",service="overloaded",route="chain",status="529"} 2`,
		`soaig_http_fallbacks_total{workspace="testfallbacks",service="refusing",route="chain",status="401"} 2`,
		`soaig_http_fallbacks_total{workspace="testfallbacks",service="closed",route="chain",status="502"} 2`,
		`soaig_http_fallbacks_total{workspace="testfallbacks",service="slow",route="chain",status="504"} 2`,
		`soaig_llm_tokens_total{workspace="testfallbacks",service="works",route="chain",model="small-2",type="output"} 20`)
}

// A plugin that has its own paths needs no route, and no service for the providers
// that it knows. Here, services of the workspace stand for them.
func TestProvidersWithoutRoute(t *testing.T) {
	providerKey := secret(t, "testproviderswithoutroute", "mistral")
	host := workspace(t, `
services:
  - {name: openai, host: echo, port: 8080, path: /status/503}
  - {name: mistral, host: echo, port: 8080, path: /llm/v1}
  - {name: claude, host: echo, port: 8080, path: /llm/v1}
consumers: [{name: ann}]
plugins:
  - name: llm
    plugin: llm-proxy
    paths: [/llm]
    hosts: [HOST]
    config:
      providers:
        - {provider: claude, models: {large: claude-1}}
        - {provider: openai, secret: mistral, models: {fast: gpt-1}}
        - {provider: anthropic, models: {fast: no-key}}
        - {provider: mistral, models: {fast: small-1}}
  - {name: budget, plugin: token-budget, route: llm, config: {budgets: [{window: day, tokens: 100000}], expected_output: 0}}
`)
	if response, body := send(t, host, "POST", "/llm/chat/completions", `{"model":"fast"}`, nil); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the path is open: got %d %s", response.StatusCode, body)
	}
	created := manage(t, "POST", "/v1/workspaces/testproviderswithoutroute/keys", `{"name":"ann","consumer":"ann"}`, 201)
	settle(t)
	ask := func(method, path, body string) (*http.Response, string) {
		return send(t, host, method, path, body, map[string]string{"Authorization": "Bearer " + created["key"].(string)})
	}

	// The gateway reads its secrets again every 10 seconds. Until then, no provider has a key.
	response, body := ask("POST", "/llm/v1/chat/completions", `{"model":"fast"}`)
	for deadline := time.Now().Add(20 * time.Second); response.StatusCode == http.StatusServiceUnavailable && time.Now().Before(deadline); {
		time.Sleep(250 * time.Millisecond)
		response, body = ask("POST", "/llm/v1/chat/completions", `{"model":"fast"}`)
	}
	if headers, sent := received(t, body); headers["Authorization"] != "Bearer "+providerKey || sent != `{"model":"small-1"}` {
		t.Errorf("the provider received %v %s", headers, sent)
	}

	// The model chooses the provider, and the address the format.
	response, body = ask("POST", "/llm/v1/messages", `{"model":"large"}`)
	if _, sent := received(t, body); response.StatusCode != http.StatusOK || sent != `{"model":"claude-1"}` {
		t.Errorf("got %d %s", response.StatusCode, body)
	}
	for request, want := range map[string]string{
		"POST /llm/chat/completions": "model_not_allowed",
		"GET /llm/models":            `"id":"fast"`,
		"GET /llm/token-budget":      `"used":220`,
		"GET /llm/files":             "unknown_endpoint",
	} {
		method, path, _ := strings.Cut(request, " ")
		if _, body := ask(method, path, `{"model":"none"}`); !strings.Contains(body, want) {
			t.Errorf("%s: got %s", request, body)
		}
	}

	// The control plane learns which key is missing.
	const missing = `"name":"anthropic","workspace":"testproviderswithoutroute"`
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		answer, err := json.Marshal(manage(t, "GET", "/v1/activity", "", 200)["missing_secrets"])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(answer), missing) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %s", answer)
		}
	}
}
