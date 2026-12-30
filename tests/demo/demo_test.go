//go:build integration

// Package demo checks what a visitor can do with the public demonstration, in
// deploy/demo: "./start.sh test demo".
package demo

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	visitorKey = "demo-key-do-not-use-in-production"
	attack     = "1' OR '1'='1' -- "
	// The gateways report every 10 seconds.
	reportTimeout = 30 * time.Second
)

// ask sends a request to the demonstration, and checks the status of the answer.
func ask(t *testing.T, method, path, body string, headers map[string]string, status int) string {
	t.Helper()
	content, _ := exchange(t, method, path, body, headers, status)
	return content
}

// exchange is ask, with the headers of the answer.
func exchange(t *testing.T, method, path, body string, headers map[string]string, status int) (string, http.Header) {
	t.Helper()
	base := os.Getenv("SOAIG_DEMO_URL")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	request, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("%s %s: status %d instead of %d: %s", method, path, response.StatusCode, status, content)
	}
	return string(content), response.Header
}

func read(t *testing.T, path string, document any) {
	t.Helper()
	if err := json.Unmarshal([]byte(ask(t, "GET", path, "", nil, 200)), document); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// eventually repeats a check that depends on the reports of the gateway.
func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(reportTimeout); !check(); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatalf("still not there after %s: %s", reportTimeout, what)
		}
	}
}

func TestVisitorsOnlyRead(t *testing.T) {
	var me struct {
		Name          string
		Administrator bool
		Roles         map[string]string
	}
	read(t, "/v1/me", &me)
	if me.Name != "demo" || me.Administrator || len(me.Roles) != 1 || me.Roles["*"] != "viewer" {
		t.Errorf("visitors are signed in as %+v", me)
	}

	for _, request := range []struct{ method, path string }{
		{"POST", "/v1/workspaces"},
		{"PUT", "/v1/workspaces/default/config"},
		{"POST", "/v1/workspaces/default/routes"},
		{"DELETE", "/v1/workspaces/default/routes/books"},
		{"DELETE", "/v1/workspaces/default/bans/192.0.2.14"},
		{"POST", "/v1/installed-plugins"},
		{"PUT", "/v1/installed-plugins/oidc"},
		{"PUT", "/v1/me/password"},
		{"POST", "/v1/me/tokens"},
		{"DELETE", "/v1/me/tokens/visitors"},
		{"POST", "/v1/mcp/tools"},
		{"PATCH", "/v1/users/demo"},
		{"PUT", "/v1/session"},
	} {
		if body := ask(t, request.method, request.path, "{}", nil, 403); !strings.Contains(body, `"read_only"`) {
			t.Errorf("%s %s was refused by something else: %s", request.method, request.path, body)
		}
	}
	// The control plane refuses by itself what only an administrator may read, whatever
	// the token that the visitor sends.
	ask(t, "GET", "/v1/users", "", map[string]string{"Authorization": "Bearer " + visitorKey}, 403)
}

func TestMarketplace(t *testing.T) {
	var offered struct{ Items []struct{ Name string } }
	read(t, "/v1/marketplace", &offered)
	if len(offered.Items) == 0 {
		t.Error("the marketplace is empty")
	}
}

func TestSignIn(t *testing.T) {
	var session struct {
		Token     string
		ExpiresAt time.Time `json:"expires_at"`
	}
	body := ask(t, "POST", "/v1/session", `{"name":"anyone","password":"anything"}`, nil, 201)
	if err := json.Unmarshal([]byte(body), &session); err != nil {
		t.Fatal(err)
	}
	if session.Token != "demo" || time.Until(session.ExpiresAt) < time.Hour {
		t.Errorf("unexpected session: %s", body)
	}
	ask(t, "DELETE", "/v1/session", "", nil, 204)
}

func TestPages(t *testing.T) {
	if home := ask(t, "GET", "/", "", nil, 200); !strings.Contains(home, "Open the portal") {
		t.Error("the home page is not in English by default")
	}
	french := map[string]string{"Accept-Language": "fr-FR,fr;q=0.9"}
	if home := ask(t, "GET", "/", "", french, 200); !strings.Contains(home, "Ouvrir le portail") {
		t.Error("the home page is not in French for who asks for it")
	}
	if portal := ask(t, "GET", "/portal/", "", nil, 200); !strings.Contains(portal, `<script src="/session.js">`) {
		t.Error("the portal asks the visitor to sign in")
	}
	ask(t, "GET", "/session.js", "", nil, 200)
	for _, path := range []string{"/metrics", "/status", "/orders", "/models/v1/chat/completions"} {
		ask(t, "GET", path, "", nil, 404)
	}
}

func TestSampleAPI(t *testing.T) {
	key := map[string]string{"X-API-Key": visitorKey}
	ask(t, "GET", "/books/3", "", nil, 401)
	if book := ask(t, "GET", "/books/3", "", key, 200); !strings.Contains(book, "Monte Cristo") {
		t.Errorf("unexpected book: %s", book)
	}
	if books := ask(t, "GET", "/books?search=jane%20austen", "", key, 200); !strings.Contains(books, "Pride") || strings.Contains(books, "Dracula") {
		t.Errorf("the search is wrong: %s", books)
	}
	ask(t, "POST", "/books", "{}", key, 403)

	tool := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_books","arguments":{"search":"verne"}}}`
	headers := map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
	if answer := ask(t, "POST", "/catalog/mcp", tool, headers, 200); !strings.Contains(answer, "Eighty Days") {
		t.Errorf("unexpected answer of the tool: %s", answer)
	}
}

// The weights send three requests out of four to the first server.
func TestUpstream(t *testing.T) {
	key := map[string]string{"X-API-Key": visitorKey}
	served := map[string]int{}
	for range 8 {
		_, headers := exchange(t, "GET", "/books/1", "", key, 200)
		served[headers.Get("X-Served-By")]++
	}
	if len(served) != 2 || served["9001"] <= served["9002"] || served["9002"] == 0 {
		t.Errorf("the servers of the books answered %v", served)
	}
}

// Nobody has the home page open yet: the demonstration sends nothing by itself.
func TestNoInventedTraffic(t *testing.T) {
	var activity struct{ Consumers []struct{ Name string } }
	eventually(t, "the consumer of the visitors", func() bool {
		read(t, "/v1/activity", &activity)
		return len(activity.Consumers) > 0
	})
	if len(activity.Consumers) > 1 || activity.Consumers[0].Name != "visitor" {
		t.Errorf("someone else than a visitor calls the API: %v", activity.Consumers)
	}
}

// The home page asks for this traffic while it is open.
func TestTraffic(t *testing.T) {
	ask(t, "GET", "/traffic", "", nil, 403)
	statuses := map[int]bool{}
	for range 15 {
		var played struct{ Status int }
		if err := json.Unmarshal([]byte(ask(t, "POST", "/traffic", "", nil, 200)), &played); err != nil {
			t.Fatal(err)
		}
		statuses[played.Status] = true
	}
	if !statuses[200] || !statuses[403] {
		t.Errorf("no customer or no attack among the requests: %v", statuses)
	}

	var visitor struct{ Address string }
	read(t, "/visitor", &visitor)
	var findings struct{ Requests []struct{ Client string } }
	eventually(t, "the attack that was played", func() bool {
		read(t, "/v1/findings", &findings)
		return len(findings.Requests) > 0
	})
	for _, finding := range findings.Requests {
		if finding.Client == visitor.Address {
			t.Error("an attack that was played carries the address of the visitor")
		}
	}
}

func TestAttack(t *testing.T) {
	var visitor struct{ Address string }
	read(t, "/visitor", &visitor)
	if !strings.HasPrefix(visitor.Address, "198.18.") && !strings.HasPrefix(visitor.Address, "198.19.") {
		t.Fatalf("the address of the visitor is not hidden: %s", visitor.Address)
	}

	path := "/reviews?search=" + url.QueryEscape(attack) + "&insult=rude"
	for range 5 {
		if body := ask(t, "GET", path, "", map[string]string{"X-Rude": attack}, 403); !strings.Contains(body, "request_blocked") {
			t.Fatalf("the firewall did not refuse the attack: %s", body)
		}
	}
	if body := ask(t, "GET", "/reviews", "", nil, 403); strings.Contains(body, "request_blocked") {
		t.Errorf("the address is not banned: %s", body)
	}

	eventually(t, "the attack and the ban of the visitor", func() bool {
		var bans struct{ Items []struct{ Address string } }
		read(t, "/v1/bans", &bans)
		for _, ban := range bans.Items {
			if ban.Address == visitor.Address {
				return strings.Contains(ask(t, "GET", "/v1/findings", "", nil, 200), visitor.Address)
			}
		}
		return false
	})
	if findings := ask(t, "GET", "/v1/findings", "", nil, 200); strings.Contains(strings.ToLower(findings), "rude") {
		t.Error("the portal shows a text that a visitor chose")
	}
}
