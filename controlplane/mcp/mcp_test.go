package mcp_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/mcp"
)

var polled mcp.Poll

func server() *mcp.Server {
	schema := json.RawMessage(`{"type":"object"}`)
	return &mcp.Server{
		Name: "test", Version: "1.2.3", Instructions: "Ask.", Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Tools: []mcp.Tool{{Name: "echo", Description: "Repeats.", InputSchema: schema, Call: func(_ context.Context, arguments json.RawMessage) (any, error) {
			switch string(arguments) {
			case `"refused"`:
				return nil, mcp.Refusal("Not this one.")
			case `"broken"`:
				return nil, errors.New("secret detail")
			case `"unreadable"`:
				return func() {}, nil
			}
			return map[string]any{"said": arguments}, nil
		}}},
		Events: []mcp.EventType{{Name: "tick", Description: "Time.", InputSchema: schema, PayloadSchema: schema, Poll: func(_ context.Context, p mcp.Poll) (mcp.Batch, error) {
			polled = p
			switch p.Cursor {
			case "bad":
				return mcp.Batch{}, mcp.Refusal("Bad cursor.")
			case "broken":
				return mcp.Batch{}, errors.New("secret detail")
			case "":
				return mcp.Batch{Cursor: "1"}, nil
			}
			return mcp.Batch{Cursor: "2", Truncated: true, HasMore: true, Events: []mcp.Event{{ID: "e", Name: "tick", Data: 7}}}, nil
		}}},
	}
}

type answer struct {
	Result map[string]any `json:"result"`
	Error  struct {
		Code    float64        `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	} `json:"error"`
	ID any `json:"id"`
}

func send(t *testing.T, body io.Reader, headers map[string]string) (int, answer) {
	t.Helper()
	request := httptest.NewRequest("POST", "/mcp", body)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	if err := server().Serve(response, request); err != nil {
		t.Fatal(err)
	}
	var a answer
	if response.Body.Len() > 0 {
		if err := json.Unmarshal(response.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(response.Body.String(), "secret") {
		t.Errorf("a detail leaks: %s", response.Body)
	}
	return response.Code, a
}

// ask sends a request as a client of 2025-11-25.
func ask(t *testing.T, method, params string) (int, answer) {
	t.Helper()
	return send(t, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+`}`), nil)
}

// askModern sends a request as a client of 2026-07-28.
func askModern(t *testing.T, method, name, members string) (int, answer) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":"a","method":"` + method + `","params":{` + members +
		`"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`
	return send(t, strings.NewReader(body), map[string]string{
		"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": method, "Mcp-Name": name,
	})
}

func TestHandshake(t *testing.T) {
	for asked, want := range map[string]string{"2025-06-18": "2025-06-18", "2025-11-25": "2025-11-25", "2024-11-05": "2025-11-25"} {
		_, a := ask(t, "initialize", `{"protocolVersion":"`+asked+`"}`)
		if a.Result["protocolVersion"] != want || a.Result["instructions"] != "Ask." || a.ID != 1.0 {
			t.Errorf("%s: %+v", asked, a)
		}
	}
	if status, _ := send(t, strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), nil); status != http.StatusAccepted {
		t.Errorf("got %d", status)
	}
	if status, a := ask(t, "ping", `{}`); status != http.StatusOK || a.Result == nil {
		t.Errorf("%d, %+v", status, a)
	}
}

func TestDiscover(t *testing.T) {
	_, a := askModern(t, "server/discover", "", "")
	extensions := a.Result["capabilities"].(map[string]any)["extensions"].(map[string]any)
	if len(a.Result["supportedVersions"].([]any)) != 3 || extensions["io.modelcontextprotocol/events"] == nil || a.Result["ttlMs"] != 60000.0 {
		t.Errorf("%+v", a)
	}
	if a.Result["resultType"] != "complete" || a.Result["_meta"] == nil || a.ID != "a" {
		t.Errorf("%+v", a)
	}
}

func TestTools(t *testing.T) {
	_, a := askModern(t, "tools/list", "", "")
	tool := a.Result["tools"].([]any)[0].(map[string]any)
	if tool["name"] != "echo" || tool["annotations"].(map[string]any)["readOnlyHint"] != true {
		t.Errorf("%+v", tool)
	}
	_, a = askModern(t, "tools/call", "echo", `"name":"echo","arguments":{"a":1},`)
	said := a.Result["structuredContent"].(map[string]any)["said"].(map[string]any)
	text := a.Result["content"].([]any)[0].(map[string]any)["text"]
	if said["a"] != 1.0 || text != `{"said":{"a":1}}` || a.Result["isError"] != false {
		t.Errorf("%+v", a)
	}
	if _, a = ask(t, "tools/call", `{"name":"echo","arguments":"refused"}`); a.Result["isError"] != true {
		t.Errorf("%+v", a)
	}
	for arguments, code := range map[string]float64{`"broken"`: -32603, `"unreadable"`: -32603} {
		if _, a = ask(t, "tools/call", `{"name":"echo","arguments":`+arguments+`}`); a.Error.Code != code {
			t.Errorf("%s: %+v", arguments, a)
		}
	}
	if _, a = ask(t, "tools/call", `{"name":"none"}`); a.Error.Code != -32602 {
		t.Errorf("%+v", a)
	}
}

func TestEvents(t *testing.T) {
	_, a := askModern(t, "events/list", "", "")
	if event := a.Result["events"].([]any)[0].(map[string]any); event["name"] != "tick" || event["delivery"].([]any)[0] != "poll" {
		t.Errorf("%+v", event)
	}
	_, a = askModern(t, "events/poll", "tick", `"name":"tick","cursor":null,`)
	if a.Result["cursor"] != "1" || len(a.Result["events"].([]any)) != 0 || a.Result["nextPollMs"] != 10000.0 || polled.Limit != 100 {
		t.Errorf("%+v, %+v", a, polled)
	}
	_, a = askModern(t, "events/poll", "tick", `"name":"tick","cursor":"1","maxEvents":5,"maxAgeMs":2000,`)
	if a.Result["hasMore"] != true || a.Result["truncated"] != true || polled.Limit != 5 || polled.MaxAge != 2*time.Second {
		t.Errorf("%+v, %+v", a, polled)
	}
	for params, code := range map[string]float64{
		`{"name":"none"}`: -32023, `{"name":"tick","cursor":"bad"}`: -32602, `{"name":"tick","cursor":"broken"}`: -32603,
		`{"name":"tick","maxEvents":-1}`: -32602,
	} {
		if _, a = ask(t, "events/poll", params); a.Error.Code != code {
			t.Errorf("%s: %+v", params, a)
		}
	}
}

func TestRefusedMessages(t *testing.T) {
	for body, code := range map[string]float64{
		`{`: -32700, `[]`: -32600, `{"jsonrpc":"1.0","id":1,"method":"ping"}`: -32600, `{"jsonrpc":"2.0","id":{},"method":"ping"}`: -32600,
		`{"jsonrpc":"2.0","id":1}`: -32600, `{"jsonrpc":"2.0","id":1,"method":"ping","params":[]}`: -32602,
	} {
		if status, a := send(t, strings.NewReader(body), nil); status != http.StatusBadRequest || a.Error.Code != code {
			t.Errorf("%s: %d, %+v", body, status, a)
		}
	}
	if status, _ := send(t, strings.NewReader(strings.Repeat(" ", 1<<20+1)), nil); status != http.StatusRequestEntityTooLarge {
		t.Errorf("got %d", status)
	}
	if _, a := send(t, iotest.ErrReader(errors.New("secret")), nil); a.Error.Code != -32603 {
		t.Errorf("%+v", a)
	}
	if status, _ := send(t, strings.NewReader(`{}`), map[string]string{"Origin": "https://example.com"}); status != http.StatusForbidden {
		t.Errorf("got %d", status)
	}
}

func TestVersions(t *testing.T) {
	if status, a := ask(t, "none", `{}`); status != http.StatusOK || a.Error.Code != -32601 {
		t.Errorf("%d, %+v", status, a)
	}
	if status, a := askModern(t, "none", "", ""); status != http.StatusNotFound || a.Error.Code != -32601 {
		t.Errorf("%d, %+v", status, a)
	}
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	status, a := send(t, strings.NewReader(ping), map[string]string{"MCP-Protocol-Version": "2030-01-01"})
	if status != http.StatusBadRequest || a.Error.Code != -32022 || a.Error.Data["requested"] != "2030-01-01" {
		t.Errorf("%d, %+v", status, a)
	}
	if _, a := send(t, strings.NewReader(ping), map[string]string{"MCP-Protocol-Version": "2026-07-28"}); a.Error.Code != -32602 {
		t.Errorf("%+v", a)
	}
}

func TestHeadersMatchTheBody(t *testing.T) {
	encoded := "=?base64?" + base64.StdEncoding.EncodeToString([]byte("echo")) + "?="
	for name, code := range map[string]float64{encoded: 0, "echo": 0, "other": -32020, "": -32020, "=?base64?!?=": -32020} {
		if _, a := askModern(t, "tools/call", name, `"name":"echo",`); a.Error.Code != code {
			t.Errorf("%q: %+v", name, a)
		}
	}
}
