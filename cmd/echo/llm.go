package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type object map[string]any

// Every answer of the false models reports the same consumption.
var (
	chatUsage = object{
		"prompt_tokens": 100, "completion_tokens": 10,
		"prompt_tokens_details": object{"cached_tokens": 40},
	}
	claudeUsage = object{"input_tokens": 60, "cache_read_input_tokens": 40, "output_tokens": 10}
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
	return encode(object{"headers": headers, "body": string(body)}), request.Stream
}

func encode(document object) string {
	text, _ := json.Marshal(document)
	return string(text)
}

func sendEvents(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range events {
		_, _ = fmt.Fprintf(w, "%s\n\n", event)
		_ = http.NewResponseController(w).Flush()
		time.Sleep(100 * time.Millisecond)
	}
}

func sendDocument(w http.ResponseWriter, document object) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, encode(document))
}

// chat speaks like the Chat Completions API of OpenAI.
func chat(w http.ResponseWriter, r *http.Request) {
	answer, stream := ask(r)
	content := object{"content": answer}
	if !stream {
		sendDocument(w, object{"choices": []object{{"message": content}}, "usage": chatUsage})
		return
	}
	sendEvents(w,
		"data: "+encode(object{"choices": []object{{"delta": content}}, "usage": nil}),
		"data: "+encode(object{"choices": []object{}, "usage": chatUsage}),
		"data: [DONE]")
}

// messages speaks like the Messages API of Anthropic.
func messages(w http.ResponseWriter, r *http.Request) {
	answer, stream := ask(r)
	if !stream {
		content := []object{{"type": "text", "text": answer}}
		sendDocument(w, object{"type": "message", "content": content, "usage": claudeUsage})
		return
	}
	started := object{"input_tokens": 60, "cache_read_input_tokens": 40, "output_tokens": 1}
	sendEvents(w,
		claudeEvent("message_start", object{"message": object{"usage": started}}),
		claudeEvent("content_block_delta", object{"delta": object{"type": "text_delta", "text": answer}}),
		claudeEvent("message_delta", object{"usage": object{"output_tokens": 10}}),
		claudeEvent("message_stop", object{}))
}

func claudeEvent(kind string, data object) string {
	data["type"] = kind
	return "event: " + kind + "\ndata: " + encode(data)
}
