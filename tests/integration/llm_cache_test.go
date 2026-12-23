//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

const cachedModels = `
services: [{name: llm, host: echo, port: 8080, path: /llm/v1}]
routes:
  - {name: openai, service: llm, hosts: [HOST], paths: [/openai]}
  - {name: anthropic, service: llm, hosts: [HOST], paths: [/anthropic]}
consumers: [{name: ann}, {name: bob}]
plugins:
  - {name: key, plugin: key-auth, config: {header_names: [Authorization]}}
  - {name: metrics, plugin: prometheus}
  - {name: openai, plugin: llm-proxy, route: openai, config: {format: openai, aliases: {f: a-model-with-a-long-name}}}
  - {name: anthropic, plugin: llm-proxy, route: anthropic, config: {format: anthropic}}
  - {name: cache, plugin: llm-cache, service: llm, config: {ttl: 600, shared: true}}
  - {name: budget, plugin: token-budget, service: llm, config: {budgets: [{window: month, tokens: 100000}], expected_output: 0}}
`

func TestModelCache(t *testing.T) {
	host := workspace(t, cachedModels)
	keys := map[string]string{}
	for _, name := range []string{"ann", "bob"} {
		document := `{"name":"` + name + `","consumer":"` + name + `"}`
		keys[name] = manage(t, "POST", "/v1/workspaces/testmodelcache/keys", document, 201)["key"].(string)
	}
	settle(t)

	ask := func(consumer, path, body string) (*http.Response, string) {
		t.Helper()
		headers := map[string]string{"Authorization": "Bearer " + keys[consumer], "Content-Type": "application/json"}
		response, answer := send(t, host, "POST", path, body, headers)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("got %d %s", response.StatusCode, answer)
		}
		return response, answer
	}
	expect := func(consumer, path, body, status string) (*http.Response, string) {
		t.Helper()
		response, answer := ask(consumer, path, body)
		if got := response.Header.Get("Cache-Status"); got != status {
			t.Errorf("%s %s: got %q, want %q", consumer, body, got, status)
		}
		return response, answer
	}
	const miss, hit = "Soaig; fwd=miss; stored", "Soaig; hit"

	calls := []struct{ path, body string }{
		{"/openai/chat/completions", `{"model":"m","messages":[]}`},
		{"/openai/chat/completions", `{"model":"m","messages":[],"stream":true}`},
		{"/anthropic/messages", `{"model":"m","messages":[]}`},
		{"/anthropic/messages", `{"model":"m","messages":[],"stream":true}`},
	}
	for _, call := range calls {
		first, fresh := expect("ann", call.path, call.body, miss)
		second, kept := expect("ann", call.path, call.body, hit)
		if fresh != kept || first.Header.Get("Content-Type") != second.Header.Get("Content-Type") {
			t.Errorf("got %q then %q", fresh, kept)
		}
		if second.Header.Get("Age") == "" {
			t.Errorf("no age in %v", second.Header)
		}
		if strings.HasPrefix(call.path, "/openai") && strings.Contains(call.body, "stream") && strings.Contains(kept, "prompt_tokens") {
			t.Errorf("the client received the consumption that it did not ask for: %s", kept)
		}
		expect("bob", call.path, call.body, miss)
	}

	// The end of a request that an alias made longer still counts.
	expect("ann", "/openai/chat/completions", `{"model":"f","messages":[],"seed":1}`, miss)
	expect("ann", "/openai/chat/completions", `{"model":"f","messages":[],"seed":2}`, miss)

	// Six calls of ann reached the provider, for 110 tokens each.
	_, budget := send(t, host, "GET", "/openai/token-budget", "", map[string]string{"Authorization": "Bearer " + keys["ann"]})
	if !strings.Contains(budget, `"used":660`) {
		t.Errorf("got %s", budget)
	}
	waitForMetrics(t, `soaig_llm_cache_requests_total{workspace="testmodelcache",route="anthropic",result="hit"} 2`)

	// The other gateways find them in Redis.
	count := `EVAL "return #redis.call('keys','soaig:cache:llm-cache:*')" 0`
	for deadline := time.Now().Add(5 * time.Second); redis(t, count) < 10; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("Redis holds %d answers", redis(t, count))
		}
	}
}
