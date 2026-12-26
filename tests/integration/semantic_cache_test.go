//go:build integration

package integration

import (
	"net/http"
	"testing"
)

const closeQuestions = `
services: [{name: llm, host: echo, port: 8080, path: /llm/v1}]
routes:
  - {name: openai, service: llm, hosts: [HOST], paths: [/openai]}
  - {name: anthropic, service: llm, hosts: [HOST], paths: [/anthropic]}
plugins:
  - {name: metrics, plugin: prometheus}
  - {name: openai, plugin: llm-proxy, route: openai, config: {format: openai}}
  - {name: anthropic, plugin: llm-proxy, route: anthropic, config: {format: anthropic}}
  - {name: exact, plugin: llm-cache, service: llm, config: {ttl: 600}}
  - name: close
    plugin: semantic-cache
    service: llm
    config:
      mode: serve
      ttl: 600
      similarity: 0.9
      tools: [search]
      embeddings: {provider: llm, model: letters}
      judge: {provider: llm, model: judge}
`

func TestSemanticCache(t *testing.T) {
	host := workspace(t, closeQuestions)
	settle(t)

	// The answer of the false model holds what it received.
	ask := func(path, messages, more, status string) string {
		t.Helper()
		body := `{"model":"m","messages":[` + messages + `]` + more + `}`
		response, answer := send(t, host, "POST", path, body, map[string]string{"Content-Type": "application/json"})
		if response.StatusCode != http.StatusOK {
			t.Fatalf("got %d %s", response.StatusCode, answer)
		}
		values := response.Header.Values("Cache-Status")
		if got := values[len(values)-1]; got != status {
			t.Errorf("%s: got %q, want %q", messages, values, status)
		}
		return answer
	}
	question := func(text string) string { return `{"role":"user","content":"` + text + `"}` }
	const (
		miss    = "Soaig-Semantic; fwd=miss; detail=miss"
		similar = "Soaig-Semantic; hit; detail=similar"
		stored  = "Soaig; fwd=miss; stored"
	)

	for _, path := range []string{"/openai/chat/completions", "/anthropic/messages"} {
		for _, more := range []string{"", `,"stream":true`} {
			first := ask(path, question("How do I pay order 12?"), more, miss)
			if second := ask(path, question("Order 12: how do I pay?"), more, similar); second != first {
				t.Errorf("got %s, want %s", second, first)
			}
			ask(path, question("How do I pay order 21?"), more, miss)
		}
	}

	// The last step of an agent answers the question that it started from.
	step := func(tool string) string {
		return `,{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"` + tool + `","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"1","content":"found"}`
	}
	const chat = "/openai/chat/completions"
	last := ask(chat, question("Where is the manual?")+step("search"), "", stored)
	if got := ask(chat, question("The manual, where is it?"), "", similar); got != last {
		t.Errorf("got %s, want %s", got, last)
	}
	ask(chat, question("Buy a red bicycle")+step("buy"), "", stored)
	ask(chat, question("Buy a bicycle, red"), "", miss)

	waitForMetrics(t, `soaig_semantic_cache_requests_total{workspace="testsemanticcache",route="anthropic",result="similar",served="true"} 2`)
}
