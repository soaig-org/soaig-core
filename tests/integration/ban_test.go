//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const banning = `
services: [{name: api, host: echo, port: 8080}]
routes:
  - {name: open, service: api, hosts: [HOST], paths: [/open]}
  - {name: private, service: api, hosts: [HOST], paths: [/private]}
plugins:
  - {name: key, plugin: key-auth, route: private}
  - {name: firewall, plugin: waf, route: open, config: {mode: block}}
  - {name: ban, plugin: ban, config: {attacks: 2, private_addresses: true}}
`

// eventually waits until check gives the expected answer.
func eventually(t *testing.T, want string, check func() string) {
	t.Helper()
	got := check()
	for deadline := time.Now().Add(20 * time.Second); got != want; got = check() {
		if time.Now().After(deadline) {
			t.Fatalf("got %q, want %q", got, want)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func TestBan(t *testing.T) {
	host := workspace(t, banning)
	outcome := func(path string) string {
		_, body := send(t, host, "GET", path, "", nil)
		for _, code := range []string{"address_banned", "request_blocked", "unauthorized"} {
			if strings.Contains(body, `"`+code+`"`) {
				return code
			}
		}
		return ""
	}
	for range 2 {
		if got := outcome("/open?id=1%27%20OR%20%271%27=%271"); got != "request_blocked" {
			t.Fatalf("got %q", got)
		}
	}
	// On every route of the workspace, before the authentication.
	for _, path := range []string{"/open", "/private"} {
		if got := outcome(path); got != "address_banned" {
			t.Errorf("%s: got %q", path, got)
		}
	}

	var address string
	list := func() string {
		address = ""
		for _, item := range manage(t, "GET", "/v1/bans?workspace=testban", "", http.StatusOK)["items"].([]any) {
			address = item.(map[string]any)["address"].(string)
		}
		if address == "" {
			return "empty"
		}
		return "banned"
	}
	eventually(t, "banned", list)
	manage(t, "DELETE", "/v1/workspaces/testban/bans/"+url.PathEscape(address), "", http.StatusNoContent)
	if got := list(); got != "empty" {
		t.Errorf("the ban is still in the list")
	}
	eventually(t, "", func() string { return outcome("/open") })
	if got := outcome("/private"); got != "unauthorized" {
		t.Errorf("got %q", got)
	}
}

func TestBanOverTheLimit(t *testing.T) {
	host := workspace(t, plain+`
plugins:
  - {name: speed, plugin: rate-limiting, config: {by: ip, limits: [{window: day, limit: 1}]}}
  - {name: ban, plugin: ban, config: {refusals: 10, private_addresses: true}}
`)
	codes := map[int]int{}
	for range 15 {
		response, _ := send(t, host, "GET", "/", "", nil)
		codes[response.StatusCode]++
	}
	if codes[200] != 1 || codes[429] != 10 || codes[403] != 4 {
		t.Errorf("got %v, want 1 answer, 10 refusals, then a ban", codes)
	}
	eventually(t, "0 attacks, 10 refusals", func() string {
		for _, item := range manage(t, "GET", "/v1/bans?workspace=testbanoverthelimit", "", http.StatusOK)["items"].([]any) {
			ban := item.(map[string]any)
			return fmt.Sprintf("%v attacks, %v refusals", ban["attacks"], ban["refusals"])
		}
		return ""
	})
}
