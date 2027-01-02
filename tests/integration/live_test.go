//go:build integration

package integration

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// The gateways only capture the requests that somebody watches, and never what may be secret.
func TestLiveRequests(t *testing.T) {
	host := workspace(t, `
services: [{name: echo, host: echo, port: 8080}]
routes:
  - {name: watched, service: echo, hosts: [HOST], paths: [/watched]}
  - {name: other, service: echo, hosts: [HOST], paths: [/other]}
`)
	address := "/v1/traffic/requests?route=watched&workspace=" + strings.TrimSuffix(host, ".test")
	next := manage(t, "GET", address, "", 200)["next"]
	var got []string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		send(t, host, "GET", "/watched?token=secret", "", nil)
		send(t, host, "GET", "/other", "", nil)
		page := manage(t, "GET", fmt.Sprintf("%s&after=%.0f", address, next), "", 200)
		next = page["next"]
		for _, item := range page["items"].([]any) {
			request := item.(map[string]any)
			got = append(got, fmt.Sprintf("%v %v%v %v", request["method"], request["host"], request["path"], request["status"]))
		}
		if len(got) > 2 {
			break
		}
	}
	slices.Sort(got)
	if got = slices.Compact(got); !slices.Equal(got, []string{"GET " + host + "/watched 200"}) {
		t.Errorf("got %q", got)
	}
}
