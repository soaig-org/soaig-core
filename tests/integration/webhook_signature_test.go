//go:build integration

package integration

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

const webhooks = `
services:
  - {name: hooks, host: echo, port: 8080}
  - {name: small, host: echo, port: 8080, max_body_size: 1000}
routes:
  - {name: github, service: hooks, hosts: [HOST], paths: [/github]}
  - {name: stripe, service: hooks, hosts: [HOST], paths: [/stripe]}
  - {name: slack, service: hooks, hosts: [HOST], paths: [/slack]}
  - {name: small, service: small, hosts: [HOST], paths: [/small]}
plugins:
  - {name: github, plugin: webhook-signature, route: github, config: {provider: github, secret: hook}}
  - {name: stripe, plugin: webhook-signature, route: stripe, config: {provider: stripe, secret: hook}}
  - {name: slack, plugin: webhook-signature, route: slack, config: {provider: slack, secret: hook, max_age: 60}}
  - {name: small, plugin: webhook-signature, route: small, config: {provider: github, secret: hook}}
`

func TestWebhookSignature(t *testing.T) {
	key := secret(t, "testwebhooksignature", "hook")
	host := workspace(t, webhooks)
	sign := func(text string) string {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(text))
		return hex.EncodeToString(mac.Sum(nil))
	}
	github := func(body string) map[string]string {
		return map[string]string{"X-Hub-Signature-256": "sha256=" + sign(body)}
	}
	stripe := func(body string, age int64) map[string]string {
		at := strconv.FormatInt(time.Now().Unix()-age, 10)
		return map[string]string{"Stripe-Signature": "t=" + at + ",v1=" + sign("old"+body) + ",v1=" + sign(at+"."+body)}
	}
	slack := func(body string, age int64) map[string]string {
		at := strconv.FormatInt(time.Now().Unix()-age, 10)
		return map[string]string{"X-Slack-Request-Timestamp": at, "X-Slack-Signature": "v0=" + sign("v0:"+at+":"+body)}
	}

	// The gateway reads its secrets again every 10 seconds.
	deadline := time.Now().Add(20 * time.Second)
	response, _ := send(t, host, "POST", "/github", "{}", github("{}"))
	for response.StatusCode == http.StatusServiceUnavailable && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		response, _ = send(t, host, "POST", "/github", "{}", github("{}"))
	}

	// Larger than what nginx keeps in memory: the gateway reads it from a file.
	large := `{"text": "é", "more": "` + strings.Repeat("x", 500_000) + `"}`
	for _, c := range []struct {
		path, body string
		headers    map[string]string
		status     int
	}{
		{"/github", large, github(large), http.StatusOK},
		{"/github", large + " ", github(large), http.StatusUnauthorized},
		{"/github", "{}", nil, http.StatusUnauthorized},
		{"/stripe", large, stripe(large, 0), http.StatusOK},
		{"/stripe", large, stripe(large, 400), http.StatusUnauthorized},
		{"/slack", "a=1&b=%20", slack("a=1&b=%20", 0), http.StatusOK},
		{"/slack", "a=1&b=%20", slack("a=1&b=%20", 100), http.StatusUnauthorized},
		{"/small", large, github(large), http.StatusRequestEntityTooLarge},
	} {
		response, answer := send(t, host, "POST", c.path, c.body, c.headers)
		if response.StatusCode != c.status {
			t.Errorf("%s: got %d, want %d", c.path, response.StatusCode, c.status)
		} else if c.status == http.StatusOK && decode(t, answer).Body != c.body {
			t.Errorf("%s: the service did not receive the body as it was sent", c.path)
		}
	}
}
