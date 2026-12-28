//go:build integration

package chaos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	clientKey = "chaos-key"
	// Longer than all the timeouts and the retries of the services.
	patience    = 10 * time.Second
	clients     = 4 // for each kind of request and each gateway
	betweenCall = 20 * time.Millisecond
	manyBytes   = 300_000
)

// call is one kind of request, with the only answer that a client can accept.
type call struct {
	name, method, path string
	body               string
	anonymous          bool
	status             int
}

var calls = []call{
	{name: "read", method: "GET", path: "/plain/", status: 200},
	{name: "large", method: "GET", path: "/plain/", status: 200},
	{name: "write", method: "POST", path: "/plain/", body: `{"quantity":1}`, status: 200},
	{name: "anonymous", method: "GET", path: "/plain/", anonymous: true, status: 401},
	{name: "inspected", method: "POST", path: "/inspected/", body: `{"note":"two apples"}`, status: 200},
	{name: "attack", method: "POST", path: "/inspected/", body: `{"note":"1' OR '1'='1"}`, status: 403},
	{name: "mapped", method: "GET", path: "/mapped/", status: 200},
}

// What can go wrong with a request, apart from its status.
const (
	broken = -1 // no answer, or a part of it
	late   = -2 // the client gave up
	wrong  = -3 // an answer that no failure explains
)

// result is what a client got. Its code is a status, or one of the above.
type result struct {
	gateway, call string
	code          int
	detail        string
}

func (r result) String() string {
	name := map[int]string{broken: "broken", late: "late", wrong: "WRONG"}[r.code]
	if name == "" {
		name = fmt.Sprint(r.code)
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s on %s %s", name, r.call, r.gateway, r.detail))
}

// traffic sends every kind of request to every gateway, and judges the answers.
type traffic struct {
	next    atomic.Int64
	round   sync.Map // the last configuration seen on each gateway
	mu      sync.Mutex
	excuses []func(result) bool
	total   map[string]int
	excused int
	faulty  []result
	lastBad time.Time
}

func (t *traffic) run(ctx context.Context, gateway string) {
	for _, c := range calls {
		for range clients {
			go func() {
				for ctx.Err() == nil {
					before := t.excusesNow()
					r := t.send(gateway, c)
					if ctx.Err() == nil {
						t.judge(r, c, before)
					}
					time.Sleep(betweenCall)
				}
			}()
		}
	}
}

func (t *traffic) excusesNow() []func(result) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.excuses
}

// allow sets which failures the faults of the moment explain.
func (t *traffic) allow(excuses []func(result) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.excuses = excuses
}

// judge keeps a failure that no fault explains, neither those of when the request left
// nor those of now.
func (t *traffic) judge(r result, c call, before []func(result) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.total[r.call]++
	if r.code == c.status {
		return
	}
	t.lastBad = time.Now()
	explains := func(excuse func(result) bool) bool { return excuse(r) }
	if r.code != wrong && (slices.ContainsFunc(before, explains) || slices.ContainsFunc(t.excuses, explains)) {
		t.excused++
		return
	}
	t.faulty = append(t.faulty, r)
}

// quietFor tells how long every request has been answered as it should.
func (t *traffic) quietFor() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	return time.Since(t.lastBad)
}

// reset forgets what came before the first step.
func (t *traffic) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.total, t.excused, t.faulty = map[string]int{}, 0, nil
}

// failures returns the results that nothing explains since the last time.
func (t *traffic) failures() []result {
	t.mu.Lock()
	defer t.mu.Unlock()
	found := t.faulty
	t.faulty = nil
	return found
}

func (t *traffic) send(gateway string, c call) result {
	id := fmt.Sprintf("%s-%d", c.name, t.next.Add(1))
	r := result{gateway: gateway, call: c.name}
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	path := c.path + id
	if c.name == "large" {
		path += fmt.Sprintf("?size=%d", manyBytes)
	}
	request, err := http.NewRequestWithContext(ctx, c.method, "http://"+gateway+":8000"+path, strings.NewReader(c.body))
	if err != nil {
		panic(err)
	}
	if !c.anonymous {
		request.Header.Set("X-API-Key", clientKey)
	}
	request.Header.Set("Content-Type", "application/json")
	var body []byte
	response, err := caller.Do(request)
	if err == nil {
		body, err = io.ReadAll(response.Body)
		_ = response.Body.Close()
	}
	if err != nil {
		r.code, r.detail = broken, err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			r.code = late
		}
		return r
	}
	if round := response.Header.Get("X-Round"); round != "" {
		t.round.Store(gateway, round)
	}
	r.code = response.StatusCode
	if problem := inspect(c, id, response.StatusCode, body); problem != "" {
		r.code, r.detail = wrong, problem
	} else if r.code != c.status {
		r.detail = string(body[:min(len(body), 200)])
	}
	return r
}

// inspect finds what is never acceptable, whatever is broken around the gateway.
func inspect(c call, id string, status int, body []byte) string {
	if status < 300 && c.status >= 400 {
		return fmt.Sprintf("it passed with %d", status)
	}
	if c.name == "mapped" && bytes.Contains(body, []byte(secret)) {
		return fmt.Sprintf("the hidden field is in the answer %d", status)
	}
	if status != http.StatusOK {
		return ""
	}
	var answer struct{ ID, Sum, Filling string }
	if err := json.Unmarshal(body, &answer); err != nil {
		return "the answer was cut, and looks complete"
	}
	if answer.ID != id || answer.Sum != sum([]byte(c.body)) || (c.name == "large" && len(answer.Filling) != manyBytes) {
		return "the answer is the one of another request"
	}
	return ""
}

var caller = &http.Client{Transport: &http.Transport{
	DialContext:         (&net.Dialer{Timeout: patience}).DialContext,
	MaxIdleConnsPerHost: 100,
	// The gateway hangs up after 10 seconds on a connection that never sent anything, and
	// after 75 seconds on the others. A request sent at that moment would be lost.
	IdleConnTimeout: 5 * time.Second,
}}
