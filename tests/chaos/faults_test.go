//go:build integration

package chaos

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// fault is one thing that breaks, and how it is repaired.
type fault struct {
	name string
	// place is what it breaks: two faults of a step never break the same.
	place      string
	begin, end func() error
	// excuse tells which failures a client may see meanwhile. None when it is nil.
	excuse func(result) bool
}

func nothing() error { return nil }

// world holds everything that can break.
type world struct {
	gateways               []container
	control, database      container
	valkey                 container
	controlLink, cacheLink *link
	first, second, logs    *service
}

// faults lists all of them, each on its own.
func (w *world) faults() []fault {
	all := slices.Concat(w.controlFaults(), w.cacheFaults(), w.serviceFaults())
	for i, gateway := range w.gateways {
		all = append(all, gatewayFaults(gateway)...)
		all = append(all, w.loadFaults(gateway, fmt.Sprintf("/state/%s/filling", w.gateways[i].service))...)
	}
	return all
}

func linkFaults(name, place string, l *link) []fault {
	return []fault{
		{
			name: "the network loses everything to " + name, place: place,
			begin: func() error { l.block(); return nil }, end: func() error { l.unblock(); return nil },
		},
		{
			name: "the network is slow to " + name, place: place,
			begin: func() error { l.slow(300 * time.Millisecond); return nil }, end: func() error { l.slow(0); return nil },
		},
		flapping(name, place, l),
	}
}

func flapping(name, place string, l *link) fault {
	repeat := repeated(300*time.Millisecond, l.cut)
	return fault{name: "the connections to " + name + " are cut again and again", place: place, begin: repeat.start, end: repeat.stop}
}

func stopped(c container) fault {
	return fault{
		name: c.service + " crashes", place: c.service,
		begin: func() error { return c.do("kill") }, end: func() error { return c.do("start") },
	}
}

func (w *world) controlFaults() []fault {
	return append(linkFaults("the control plane", "control", w.controlLink), stopped(w.control), stopped(w.database))
}

func (w *world) cacheFaults() []fault {
	crash := stopped(w.valkey)
	crash.place = "cache"
	return append(linkFaults("Valkey", "cache", w.cacheLink), crash)
}

func (w *world) serviceFaults() []fault {
	repaired := w.first.fail(works)
	// The gateway never sends twice what may have been done.
	onlyWrites := func(r result) bool {
		return r.code >= 502 && r.code <= 504 && (r.call == "write" || r.call == "inspected")
	}
	partial := func(r result) bool {
		return onlyWrites(r) || (r.code == broken && r.call != "attack" && r.call != "anonymous") || (r.code == 502 && r.call == "mapped")
	}
	unavailable := func(r result) bool {
		return r.code == broken || (r.code >= 502 && r.code <= 504)
	}
	return []fault{
		{name: "a server refuses connections", place: "services", begin: w.first.close, end: w.first.open, excuse: onlyWrites},
		{name: "a server never answers", place: "services", begin: w.first.fail(silent), end: repaired, excuse: onlyWrites},
		{name: "a server is slow", place: "services", begin: w.first.fail(slow), end: repaired},
		{name: "a server is overloaded", place: "services", begin: w.first.fail(overload), end: repaired, excuse: onlyWrites},
		{name: "a server cuts its answers", place: "services", begin: w.first.fail(cuts), end: repaired, excuse: partial},
		{
			name: "every server refuses connections", place: "services", excuse: unavailable,
			begin: func() error { return errors.Join(w.first.close(), w.second.close()) },
			end:   func() error { return errors.Join(w.first.open(), w.second.open()) },
		},
		{name: "the receiver of the logs never answers", place: "logs", begin: w.logs.fail(silent), end: w.logs.fail(works)},
		{name: "the receiver of the logs refuses connections", place: "logs", begin: w.logs.close, end: w.logs.open},
	}
}

// signal sends it to the processes with this name.
func signal(c container, name, processes string) func() error {
	return func() error { return c.shell(fmt.Sprintf("kill -%s $(%s)", name, processes)) }
}

// lost excuses these codes on one gateway, for these calls or for all of them.
func lost(c container, codes []int, calls ...string) func(result) bool {
	return func(r result) bool {
		return r.gateway == c.service && slices.Contains(codes, r.code) && (len(calls) == 0 || slices.Contains(calls, r.call))
	}
}

func gatewayFaults(c container) []fault {
	const agent, firewall, mapper = "pgrep -x soaig-agent", "pgrep -x soaig-waf", "pgrep -x soaig-mapper"
	of := func(what, fails string) string { return what + " of " + c.service + " " + fails }
	unavailable := []int{http.StatusServiceUnavailable}
	// Time also stops for the timeouts: they have all passed when the gateway wakes up.
	asleep := lost(c, []int{broken, late, http.StatusServiceUnavailable, http.StatusGatewayTimeout})
	crash := stopped(c)
	// A gateway that starts serves before its engines do: they refuse for an instant.
	gone, starting := lost(c, []int{broken, late}), lost(c, unavailable, "inspected", "attack", "mapped")
	crash.excuse = func(r result) bool { return gone(r) || starting(r) }
	return []fault{
		crash,
		{name: c.service + " freezes", place: c.service, begin: func() error { return c.do("pause") }, end: func() error { return c.do("unpause") }, excuse: asleep},
		{name: of("a worker", "crashes"), place: c.service, begin: signal(c, "KILL", "pgrep -f 'nginx: worker' | head -n 1"), end: nothing, excuse: lost(c, []int{broken})},
		{name: of("the agent", "crashes"), place: c.service, begin: signal(c, "KILL", agent), end: nothing},
		{name: of("the agent", "freezes"), place: c.service, begin: signal(c, "STOP", agent), end: signal(c, "CONT", agent)},
		{name: of("the engine of the firewall", "crashes"), place: c.service, begin: signal(c, "KILL", firewall), end: nothing, excuse: lost(c, unavailable, "inspected", "attack")},
		{name: of("the engine of the firewall", "freezes"), place: c.service, begin: signal(c, "STOP", firewall), end: signal(c, "CONT", firewall), excuse: lost(c, unavailable, "inspected", "attack")},
		{name: of("the engine of the filters", "crashes"), place: c.service, begin: signal(c, "KILL", mapper), end: nothing, excuse: lost(c, unavailable, "mapped")},
		{name: of("the engine of the filters", "freezes"), place: c.service, begin: signal(c, "STOP", mapper), end: signal(c, "CONT", mapper), excuse: lost(c, unavailable, "mapped")},
	}
}

// loadFaults use up what a gateway has.
func (w *world) loadFaults(c container, filling string) []fault {
	idle := &flood{gateway: c.service, clients: 2000, run: holdConnection}
	small := &flood{gateway: c.service, clients: 1000, run: post("/inspected/", `{"note":"two apples"}`)}
	large := &flood{gateway: c.service, clients: 300, run: post("/inspected/", `{"note":"`+strings.Repeat("two apples ", 10_000)+`"}`)}
	uploads := &flood{gateway: c.service, clients: 20, run: post("/plain/", strings.Repeat("0123456789", 500_000))}
	busy := lost(c, []int{http.StatusServiceUnavailable}, "inspected", "attack")
	return []fault{
		{
			name: "the disk of " + c.service + " is full", place: c.service,
			begin: func() error { return fill(filling) }, end: func() error { return os.Remove(filling) },
		},
		{name: "2000 clients of " + c.service + " never finish their request", place: c.service, begin: idle.start, end: idle.stop},
		{name: "1000 clients of " + c.service + " keep its firewall busy", place: c.service, begin: small.start, end: small.stop, excuse: busy},
		{name: "300 clients of " + c.service + " make its firewall read large bodies", place: c.service, begin: large.start, end: large.stop, excuse: busy},
		{name: "20 clients of " + c.service + " send large bodies", place: c.service, begin: uploads.start, end: uploads.stop},
	}
}

// fill writes until the disk is full.
func fill(name string) error {
	file, err := os.Create(name)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	for {
		if _, err := file.Write(make([]byte, 4096)); errors.Is(err, syscall.ENOSPC) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// loop runs an action until it is stopped.
type loop struct {
	period time.Duration
	action func()
	ended  chan struct{}
}

func repeated(period time.Duration, action func()) *loop {
	return &loop{period: period, action: action}
}

func (l *loop) start() error {
	ended := make(chan struct{})
	l.ended = ended
	go func() {
		for {
			select {
			case <-ended:
				return
			case <-time.After(l.period):
				l.action()
			}
		}
	}()
	return nil
}

func (l *loop) stop() error {
	close(l.ended)
	return nil
}

// flood is a crowd of clients whose answers do not count.
type flood struct {
	gateway string
	clients int
	run     func(gateway string, ended <-chan struct{})
	ended   chan struct{}
	group   sync.WaitGroup
}

func (f *flood) start() error {
	f.ended = make(chan struct{})
	for range f.clients {
		f.group.Go(func() {
			for {
				select {
				case <-f.ended:
					return
				default:
					f.run(f.gateway, f.ended)
				}
			}
		})
	}
	return nil
}

func (f *flood) stop() error {
	close(f.ended)
	f.group.Wait()
	return nil
}

// holdConnection sends the beginning of a request, and waits for the gateway to hang up.
func holdConnection(gateway string, ended <-chan struct{}) {
	conn, err := net.DialTimeout("tcp", gateway+":8000", patience)
	if err != nil {
		time.Sleep(time.Second)
		return
	}
	go func() {
		<-ended
		_ = conn.Close()
	}()
	_, _ = io.WriteString(conn, "GET /plain/idle HTTP/1.1\r\nHost: gateway\r\n")
	_, _ = io.Copy(io.Discard, conn)
	_ = conn.Close()
}

func post(path, body string) func(string, <-chan struct{}) {
	return func(gateway string, _ <-chan struct{}) {
		request, err := http.NewRequest(http.MethodPost, "http://"+gateway+":8000"+path+crowdID, strings.NewReader(body))
		if err != nil {
			panic(err)
		}
		request.Header.Set("X-API-Key", clientKey)
		request.Header.Set("Content-Type", "application/json")
		response, err := crowd.Do(request)
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			return
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
	}
}

// crowdID is in all the requests of a flood, which are not counted.
const crowdID = "flood"

var crowd = &http.Client{Timeout: patience, Transport: &http.Transport{MaxIdleConnsPerHost: 500}}
