//go:build integration

package chaos

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The ways a service can fail.
const (
	works    = ""
	slow     = "slow"
	silent   = "silent"
	cuts     = "cuts"
	overload = "overload"
)

const slowness = 500 * time.Millisecond

// secret is in every answer. The route "mapped" removes it.
const secret = "do-not-show"

// service is one server behind the gateways, or what receives their logs.
type service struct {
	address string
	server  *http.Server
	mode    atomic.Value
	orders  *orders
}

// orders counts how many times each POST arrives.
type orders struct {
	mu    sync.Mutex
	times map[string]int
}

func (o *orders) add(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.times[id]++
}

// repeated returns the orders that arrived more than once.
func (o *orders) repeated() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var ids []string
	for id, times := range o.times {
		if times > 1 {
			ids = append(ids, id)
		}
	}
	return ids
}

func newService(address string, o *orders) (*service, error) {
	s := &service{address: address, orders: o}
	s.mode.Store(works)
	return s, s.open()
}

func (s *service) open() error {
	listener, err := net.Listen("tcp", s.address)
	if err != nil {
		return err
	}
	s.server = &http.Server{Handler: s, ReadHeaderTimeout: time.Minute}
	go func() { _ = s.server.Serve(listener) }()
	return nil
}

// close refuses the connections, and cuts the ones that are open.
func (s *service) close() error { return s.server.Close() }

func (s *service) fail(mode string) func() error {
	return func() error {
		s.mode.Store(mode)
		return nil
	}
}

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	if r.Method == http.MethodPost && id != crowdID && s.orders != nil {
		s.orders.add(id)
	}
	mode := s.mode.Load()
	switch mode {
	case slow:
		wait(r.Context(), slowness)
	case silent:
		wait(r.Context(), time.Minute)
	case overload:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	answer, _ := json.Marshal(map[string]string{
		"id": id, "sum": sum(body), "secret": secret, "filling": strings.Repeat("0123456789", size/10),
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(answer)))
	if mode == cuts {
		_, _ = w.Write(answer[:len(answer)/2])
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	}
	_, _ = w.Write(answer)
}

func sum(body []byte) string { return fmt.Sprintf("%x", sha256.Sum256(body)) }

func wait(ctx context.Context, duration time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(duration):
	}
}
