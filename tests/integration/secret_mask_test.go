//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
)

const maskedPrompts = `
services:
  - {name: closed, host: echo, port: 1, path: /llm/v1, connect_timeout: 1000}
  - {name: llm, host: echo, port: 8080, path: /llm/v1}
routes:
  - {name: chat, service: closed, hosts: [HOST], paths: [/chat]}
  - {name: messages, service: llm, hosts: [HOST], paths: [/messages]}
plugins:
  - {name: metrics, plugin: prometheus}
  - {name: chat, plugin: llm-proxy, route: chat, config: {format: openai, fallbacks: [{service: llm, models: {m: other}}]}}
  - {name: messages, plugin: llm-proxy, route: messages, config: {format: anthropic}}
  - {name: mask-chat, plugin: secret-mask, route: chat}
  - {name: mask-messages, plugin: secret-mask, route: messages, config: {types: [email]}}
`

func TestSecretMask(t *testing.T) {
	host := workspace(t, maskedPrompts)
	settle(t)
	ask := func(path, text string) (int, string) {
		t.Helper()
		body := `{"model":"m","messages":[{"role":"user","content":"` + text + `"}]}`
		response, answer := send(t, host, "POST", path, body, map[string]string{"Content-Type": "application/json"})
		return response.StatusCode, answer
	}
	const text = "bob@example.com paid with 4111 1111 1111 1111"

	// The answer of the false model holds what it received. On this route the first
	// provider is down: the second one must not receive the values either.
	for path, want := range map[string]string{
		"/chat/chat/completions": "[EMAIL_1] paid with [CARD_1]",
		"/messages/messages":     "[EMAIL_1] paid with 4111 1111 1111 1111",
	} {
		status, answer := ask(path, text)
		if status != http.StatusOK || !strings.Contains(answer, want) || strings.Contains(answer, "bob@") {
			t.Errorf("%s: got %d %s, want %s", path, status, answer, want)
		}
	}

	if response, answer := send(t, host, "POST", "/messages/messages", text, nil); response.StatusCode != http.StatusBadRequest {
		t.Errorf("a body that is not JSON: got %d %s", response.StatusCode, answer)
	}
	waitForMetrics(t, `soaig_secret_mask_values_total{workspace="testsecretmask",route="chat",type="card"} 1`)
}
