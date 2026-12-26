//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// waitForCosts waits until the costs of a workspace are these lines, which start with the
// service.
func waitForCosts(t *testing.T, workspace, want string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		_, file := call(t, "GET", admin+"/v1/costs?format=csv&workspace="+workspace, "", map[string]string{"Authorization": "Bearer " + token})
		_, lines, _ := strings.Cut(file, "\n")
		got = regexp.MustCompile(`(?m)^[0-9-]+,`+workspace+`,`).ReplaceAllString(lines, "")
		if got == want {
			return
		}
	}
	t.Errorf("got  %s\nwant %s", got, want)
}

// The first provider is down: the prices of the one that answers apply. Each consumer has
// its own budget.
func TestCostsOfTokens(t *testing.T) {
	host := workspace(t, `
services: [{name: closed, host: echo, port: 1}, {name: llm, host: echo, port: 8080, path: /llm/v1}]
consumers: [{name: ann}, {name: bob}]
plugins:
  - name: ai
    plugin: llm-proxy
    hosts: [HOST]
    paths: [/ai]
    config: {providers: [{provider: closed, models: {m: small}}, {provider: llm, models: {m: large}}]}
  - name: price
    plugin: pricing
    config:
      currency: USD
      token_prices:
        - {provider: closed, input: 1000000, output: 1000000}
        - {provider: llm, model: large, input: 1000, cached_input: 100, output: 5000}
      consumer_budget: 0.2
      over_budget: block
`)
	name := strings.TrimSuffix(host, ".test")
	keys := map[string]string{}
	for _, consumer := range []string{"ann", "bob"} {
		keys[consumer] = manage(t, "POST", "/v1/workspaces/"+name+"/keys", `{"name":"`+consumer+`","consumer":"`+consumer+`"}`, 201)["key"].(string)
	}
	settle(t)
	ask := func(consumer string) (*http.Response, string) {
		return send(t, host, "POST", "/ai/chat/completions", `{"model":"m"}`, map[string]string{"Authorization": "Bearer " + keys[consumer]})
	}
	// Each call costs 60 x 0.001 + 40 x 0.0001 + 10 x 0.005 = 0.114.
	for i, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		if response, body := ask("ann"); response.StatusCode != want {
			t.Errorf("call %d: got %d %s", i, response.StatusCode, body)
		}
	}
	if response, body := ask("bob"); response.StatusCode != http.StatusOK {
		t.Errorf("another consumer: got %d %s", response.StatusCode, body)
	}

	lines := func(consumer string, calls int) string {
		line := func(price, calls, cost, tokens string) string {
			return fmt.Sprintf("closed,ai,%s,%s,USD,%s,%s,%s\n", consumer, price, calls, cost, tokens)
		}
		cost := func(one float64) string { return fmt.Sprint(one * float64(calls)) }
		return line("0", fmt.Sprint(calls), "0", ",,,0") +
			line("100", "0", cost(0.004), fmt.Sprintf("llm,large,cached_input,%d", 40*calls)) +
			line("1000", "0", cost(0.06), fmt.Sprintf("llm,large,input,%d", 60*calls)) +
			line("5000", "0", cost(0.05), fmt.Sprintf("llm,large,output,%d", 10*calls))
	}
	waitForCosts(t, name, lines("ann", 2)+lines("bob", 1))

	var budgets []string
	for _, item := range manage(t, "GET", "/v1/cost-budgets?workspace="+name, "", 200)["items"].([]any) {
		b := item.(map[string]any)
		budgets = append(budgets, fmt.Sprintf("%v %v/%v %v", b["consumer"], b["spent"], b["budget"], b["each_consumer"]))
	}
	if want := []string{"ann 0.228/0.2 true", "bob 0.114/0.2 true"}; !slices.Equal(budgets, want) {
		t.Errorf("got %v, want %v", budgets, want)
	}
}
