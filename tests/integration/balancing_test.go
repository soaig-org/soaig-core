//go:build integration

package integration

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// named starts a server that answers with its name, and returns its target for an upstream.
// A request on /slow waits until release is closed.
func named(t *testing.T, name string, started chan<- string, release <-chan struct{}) string {
	t.Helper()
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			started <- name
			<-release
		}
		w.Header().Add("Set-Cookie", "app="+name)
		_, _ = io.WriteString(w, name)
	})
	host, port, _ := strings.Cut(strings.TrimPrefix(server, "http://"), ":")
	return "{host: " + host + ", port: " + port + ", weight: 1}"
}

func TestSessionsStayOnTheirServer(t *testing.T) {
	a, b := named(t, "a", nil, nil), named(t, "b", nil, nil)
	configuration := func(targets ...string) string {
		return `
upstreams: [{name: pair, keep_sessions: true, targets: [` + strings.Join(targets, ", ") + `]}]
services: [{name: pair, host: pair.local, upstream: pair}]
routes: [{name: all, service: pair, hosts: [HOST]}]
`
	}
	host := workspace(t, configuration(a, b))

	// ask returns the name of the server, and the cookie that the gateway gives, if any.
	ask := func(cookie string) (string, string) {
		t.Helper()
		response, name := send(t, host, "GET", "/", "", map[string]string{"Cookie": "other=1; " + cookie})
		if response.StatusCode != 200 {
			t.Fatalf("got %d, %s", response.StatusCode, name)
		}
		given := ""
		for _, c := range response.Cookies() {
			if c.Name != "app" {
				given = c.Name + "=" + c.Value
			}
		}
		if len(response.Cookies()) == 0 {
			t.Error("the cookie of the service is lost")
		}
		return name, given
	}
	stays := func(name, cookie string) {
		t.Helper()
		for range 8 {
			if got, given := ask(cookie); got != name || given != "" {
				t.Fatalf("session of %s: got %s and the cookie %q", name, got, given)
			}
		}
	}

	sessions := map[string]string{}
	for range 20 {
		name, cookie := ask("")
		sessions[name] = cookie
	}
	if len(sessions) != 2 {
		t.Fatalf("new sessions only go to %v", sessions)
	}
	stays("a", sessions["a"])
	stays("b", sessions["b"])

	// Weight 0: the sessions go on, and no other begins there.
	apply(t, strings.TrimSuffix(host, ".test"), configuration(strings.Replace(a, "weight: 1", "weight: 0", 1), b))
	stays("a", sessions["a"])
	for range 8 {
		if name, _ := ask(""); name != "b" {
			t.Fatalf("a new session goes to %s", name)
		}
	}

	// The server is gone: its sessions move once.
	apply(t, strings.TrimSuffix(host, ".test"), configuration(b))
	name, cookie := ask(sessions["a"])
	if name != "b" || cookie != sessions["b"] {
		t.Fatalf("got %s and the cookie %q, want b and %q", name, cookie, sessions["b"])
	}
	stays("b", cookie)
}

func TestLeastRequests(t *testing.T) {
	started, release := make(chan string, 1), make(chan struct{})
	a, b := named(t, "a", started, release), named(t, "b", started, release)
	host := workspace(t, `
upstreams: [{name: pair, balancing: least_requests, targets: [`+a+`, `+b+`]}]
services: [{name: pair, host: pair.local, upstream: pair}]
routes: [{name: all, service: pair, hosts: [HOST]}]
`)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = send(t, host, "GET", "/slow", "", nil)
	}()
	busy := <-started
	for range 20 {
		if _, name := send(t, host, "GET", "/", "", nil); name == busy {
			t.Fatalf("a request goes to %s, which is the busiest", name)
		}
	}
	close(release)
	<-finished

	// Once the request is over, both are equal again.
	seen := map[string]bool{}
	for deadline := time.Now().Add(5 * time.Second); len(seen) < 2 && time.Now().Before(deadline); {
		_, name := send(t, host, "GET", "/", "", nil)
		seen[name] = true
	}
	if len(seen) != 2 {
		t.Errorf("only %v answers", seen)
	}
}
