// Package mcp answers the Model Context Protocol over HTTP, for a server that has tools
// and events and nothing else.
//
// Two generations of the protocol share the endpoint, as in the plugin mcp of the
// gateway. Since 2026-07-28, every request describes itself. The older ones begin with
// "initialize". Neither needs a session: any instance can answer any request.
package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

// The versions of the protocol.
const (
	modern = "2026-07-28"
	legacy = "2025-11-25"
	oldest = "2025-06-18"
)

const (
	meta            = "io.modelcontextprotocol/"
	eventsExtension = meta + "events"
	maxMessageBytes = 1 << 20
	// How long a client may keep the lists.
	listTTLMilliseconds = 60_000
)

// Error codes of JSON-RPC, then of MCP.
const (
	parseError         = -32700
	invalidRequest     = -32600
	methodNotFound     = -32601
	invalidParams      = -32602
	internalError      = -32603
	headerMismatch     = -32020
	unsupportedVersion = -32022
	notFound           = -32023
)

// Tool is something that an agent may ask.
type Tool struct {
	Name        string
	Description string
	// InputSchema is the JSON Schema of the arguments.
	InputSchema json.RawMessage
	// Call returns a value that becomes a JSON object. A Refusal goes to the model.
	Call func(ctx context.Context, arguments json.RawMessage) (any, error)
}

// Refusal is an error that the caller can correct.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Server holds what is offered.
type Server struct {
	Name, Version string
	// Instructions tell the model how to use the tools.
	Instructions string
	Tools        []Tool
	Events       []EventType
	Logger       *slog.Logger
}

type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// params holds what the methods and the headers read.
type params struct {
	Name            string          `json:"name"`
	Arguments       json.RawMessage `json:"arguments"`
	ProtocolVersion string          `json:"protocolVersion"`
	Meta            struct {
		Version      string         `json:"io.modelcontextprotocol/protocolVersion"`
		Capabilities map[string]any `json:"io.modelcontextprotocol/clientCapabilities"`
	} `json:"_meta"`
	pollParams
}

// failure is an error of the protocol, with its HTTP status.
type failure struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
	status  int
}

func (f *failure) Error() string { return f.Message }

func refuse(status, code int, text string) *failure {
	return &failure{Code: code, Message: text, status: status}
}

// Serve answers a request that is already authenticated.
func (s *Server) Serve(w http.ResponseWriter, r *http.Request) error {
	if r.Header.Get("Origin") != "" {
		// No web page needs this address. One of another site must not use the network
		// position of its visitor.
		return s.fail(w, nil, refuse(http.StatusForbidden, invalidRequest, "A web page may not connect."))
	}
	m, p, err := read(r)
	if err != nil {
		return s.fail(w, m.ID, err)
	}
	if m.ID == nil {
		w.WriteHeader(http.StatusAccepted) // a notification: there is nothing to answer
		return nil
	}
	isModern, err := checkVersion(r.Header, m.Method, p)
	if err != nil {
		return s.fail(w, m.ID, err)
	}
	result, err := s.answer(r.Context(), m.Method, p)
	if err != nil {
		return s.fail(w, m.ID, statusFor(err, isModern))
	}
	result["resultType"] = "complete"
	result["_meta"] = map[string]any{meta + "serverInfo": s.info()}
	reply(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	return nil
}

// fail answers with an error of the protocol. The details of the others stay in the logs.
func (s *Server) fail(w http.ResponseWriter, id json.RawMessage, err error) error {
	var known *failure
	if !errors.As(err, &known) {
		s.Logger.Error("an MCP request failed", "error", err)
		known = refuse(http.StatusOK, internalError, "The control plane hit an unexpected error.")
	}
	body := map[string]any{"jsonrpc": "2.0", "error": known}
	if id != nil {
		body["id"] = id
	}
	reply(w, known.status, body)
	return nil
}

// statusFor gives an unknown method the status that each generation expects.
func statusFor(err error, isModern bool) error {
	var known *failure
	if isModern && errors.As(err, &known) && known.Code == methodNotFound {
		return refuse(http.StatusNotFound, known.Code, known.Message)
	}
	return err
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // the client is gone
}

func read(r *http.Request) (message, params, error) {
	var m message
	var p params
	content, err := io.ReadAll(io.LimitReader(r.Body, maxMessageBytes+1))
	if err != nil {
		return m, p, err
	}
	if len(content) > maxMessageBytes {
		return m, p, refuse(http.StatusRequestEntityTooLarge, invalidRequest, "The message is too large.")
	}
	if !json.Valid(content) {
		return m, p, refuse(http.StatusBadRequest, parseError, "The body is not valid JSON.")
	}
	if err := json.Unmarshal(content, &m); err != nil || m.Version != "2.0" || m.Method == "" || !isID(m.ID) {
		return message{}, p, refuse(http.StatusBadRequest, invalidRequest, "One JSON-RPC request is expected.")
	}
	if m.Params != nil {
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return m, p, refuse(http.StatusBadRequest, invalidParams, "params is not valid.")
		}
	}
	return m, p, nil
}

// isID accepts a text or a number, or nothing.
func isID(id json.RawMessage) bool {
	return id == nil || id[0] == '"' || id[0] == '-' || id[0] >= '0' && id[0] <= '9'
}

// checkVersion tells whether the request is one of the modern generation.
func checkVersion(header http.Header, method string, p params) (bool, error) {
	announced := p.Meta.Version
	if announced == "" {
		announced = header.Get("MCP-Protocol-Version")
	}
	switch {
	case method == "initialize", announced == "", announced == legacy, announced == oldest:
		return false, nil
	case announced != modern:
		err := refuse(http.StatusBadRequest, unsupportedVersion, "Unsupported protocol version")
		err.Data = map[string]any{"supported": versions(), "requested": announced}
		return false, err
	case p.Meta.Version == "" || p.Meta.Capabilities == nil:
		return false, refuse(http.StatusBadRequest, invalidParams, "_meta must hold the protocol version and the client capabilities.")
	}
	return true, checkHeaders(header, method, p)
}

// checkHeaders refuses a request whose headers, that intermediaries trust, do not say the
// same as its body.
func checkHeaders(header http.Header, method string, p params) error {
	expected := map[string]string{"MCP-Protocol-Version": modern, "Mcp-Method": method}
	if method == "tools/call" || method == "events/poll" {
		expected["Mcp-Name"] = p.Name
	}
	for name, value := range expected {
		if decoded(header.Get(name)) != value {
			return refuse(http.StatusBadRequest, headerMismatch, "The header "+name+" does not match the body.")
		}
	}
	return nil
}

// decoded reads a header that may be encoded, because names are not always ASCII.
func decoded(value string) string {
	encoded, found := strings.CutPrefix(value, "=?base64?")
	if !found {
		return value
	}
	text, _ := base64.StdEncoding.DecodeString(strings.TrimSuffix(encoded, "?="))
	return string(text) // empty when it cannot be read, which matches nothing
}

func versions() []string { return []string{modern, legacy, oldest} }
