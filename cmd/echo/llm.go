package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Every answer of the false models reports the same consumption.
const (
	chatUsage   = `"usage":{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":40}}`
	claudeUsage = `"usage":{"input_tokens":60,"cache_read_input_tokens":40,"output_tokens":10}`
)

// ask reads a request sent to a false model. The model answers with what it
// received, as text.
func ask(r *http.Request) (answer string, stream bool) {
	body, _ := io.ReadAll(r.Body)
	var request struct {
		Stream bool `json:"stream"`
	}
	_ = json.Unmarshal(body, &request)
	headers := map[string]string{}
	for name := range r.Header {
		headers[http.CanonicalHeaderKey(name)] = r.Header.Get(name)
	}
	received, _ := json.Marshal(map[string]any{"headers": headers, "body": string(body)})
	text, _ := json.Marshal(string(received))
	return string(text), request.Stream
}

func sendEvents(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range events {
		_, _ = fmt.Fprintf(w, "%s\n\n", event)
		_ = http.NewResponseController(w).Flush()
		time.Sleep(100 * time.Millisecond)
	}
}

func sendDocument(w http.ResponseWriter, document string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, document)
}

// chat speaks like the Chat Completions API of OpenAI.
func chat(w http.ResponseWriter, r *http.Request) {
	answer, stream := ask(r)
	if !stream {
		sendDocument(w, `{"choices":[{"message":{"content":`+answer+`}}],`+chatUsage+`}`)
		return
	}
	sendEvents(w, `data: {"choices":[{"delta":{"content":`+answer+`}}],"usage":null}`, `data: {"choices":[],`+chatUsage+`}`, "data: [DONE]")
}

// messages speaks like the Messages API of Anthropic.
func messages(w http.ResponseWriter, r *http.Request) {
	answer, stream := ask(r)
	if !stream {
		sendDocument(w, `{"type":"message","content":[{"type":"text","text":`+answer+`}],`+claudeUsage+`}`)
		return
	}
	sendEvents(w,
		"event: message_start\ndata: "+`{"type":"message_start","message":{"usage":{"input_tokens":60,"cache_read_input_tokens":40,"output_tokens":1}}}`,
		"event: content_block_delta\ndata: "+`{"type":"content_block_delta","delta":{"type":"text_delta","text":`+answer+`}}`,
		"event: message_delta\ndata: "+`{"type":"message_delta","usage":{"output_tokens":10}}`,
		"event: message_stop\ndata: "+`{"type":"message_stop"}`)
}
