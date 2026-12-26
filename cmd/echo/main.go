// Command echo is the upstream used in development and tests. It describes the
// request it received.
//
//	/status/503   answers with that status, also to the paths below
//	/delay/250    waits 250 ms first, also for the paths below
//	/stream/5     sends 5 server-sent events, 100 ms apart
//	/bytes/1024   sends that many bytes
//	/connections  counts the connections accepted since the start
//	/upgrade      switches to a protocol that echoes every byte
//	/llm/v1/      answers like the models of OpenAI and Anthropic, see llm.go
//	/oauth/token  gives access tokens, see oauth.go
//	/session      opens a session with a cookie
//	/number       gives a new number each time, with the headers of its query
//	/cut          stops in the middle of its answer
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const maxNumber = 100 << 20

func number(r *http.Request) int {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 || n > maxNumber {
		return 0
	}
	return n
}

func describe(w http.ResponseWriter, r *http.Request, status int) {
	body, _ := io.ReadAll(r.Body)
	headers := map[string]string{}
	for name, values := range r.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	host, _ := os.Hostname()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"server": host, "method": r.Method, "uri": r.RequestURI, "host": r.Host,
		"headers": headers, "body": string(body),
	})
}

var connections atomic.Int64

func countConnections(_ net.Conn, state http.ConnState) {
	if state == http.StateNew {
		connections.Add(1)
	}
}

func upgrade(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") == "" {
		w.WriteHeader(http.StatusUpgradeRequired)
		return
	}
	conn, stream, err := http.NewResponseController(w).Hijack()
	if err != nil {
		log.Print(err)
		return
	}
	defer func() { _ = conn.Close() }()
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", r.Header.Get("Upgrade"))
	_, _ = io.Copy(conn, stream)
}

func answerStatus(w http.ResponseWriter, r *http.Request) {
	status := number(r)
	if status < 200 || status > 599 {
		status = http.StatusBadRequest
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	describe(w, r, status)
}

func answerLate(w http.ResponseWriter, r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-time.After(time.Duration(number(r)) * time.Millisecond):
		describe(w, r, http.StatusOK)
	}
}

var numbers atomic.Int64

func answerNumber(w http.ResponseWriter, r *http.Request) {
	for name, values := range r.URL.Query() {
		w.Header()[http.CanonicalHeaderKey(name)] = values
	}
	_, _ = fmt.Fprint(w, numbers.Add(1))
}

func cut(w http.ResponseWriter, _ *http.Request) {
	_, _ = fmt.Fprint(w, numbers.Add(1))
	_ = http.NewResponseController(w).Flush()
	panic(http.ErrAbortHandler)
}

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/connections", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, connections.Load()) })
	mux.HandleFunc("/upgrade", upgrade)
	mux.HandleFunc("POST /llm/v1/chat/completions", chat)
	mux.HandleFunc("POST /llm/v1/embeddings", embeddings)
	mux.HandleFunc("POST /llm/v1/messages", messages)
	mux.HandleFunc("POST /oauth/token", token)
	mux.HandleFunc("/session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "session=1")
		describe(w, r, http.StatusOK)
	})
	mux.HandleFunc("/number", answerNumber)
	mux.HandleFunc("/cut", cut)
	for _, below := range []string{"", "/{path...}"} {
		mux.HandleFunc("/status/{n}"+below, answerStatus)
		mux.HandleFunc("/delay/{n}"+below, answerLate)
	}
	mux.HandleFunc("/stream/{n}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range number(r) {
			_, _ = fmt.Fprintf(w, "data: %d\n\n", i)
			_ = http.NewResponseController(w).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
	mux.HandleFunc("/bytes/{n}", func(w http.ResponseWriter, r *http.Request) {
		n := number(r)
		w.Header().Set("Content-Length", strconv.Itoa(n))
		_, _ = io.CopyN(w, zeros{}, int64(n))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { describe(w, r, http.StatusOK) })
	return mux
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func main() {
	server := &http.Server{Addr: ":8080", Handler: handler(), ReadHeaderTimeout: 10 * time.Second, ConnState: countConnections}
	log.Fatal(server.ListenAndServe())
}
