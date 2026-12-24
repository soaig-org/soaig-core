//go:build integration

// Package chaos breaks two gateways and everything around them, at random, while clients
// check every answer. The same seed gives the same plan.
package chaos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	workspace = "chaos"
	admin     = "http://real-control-plane:8001"

	changeEvery = 2 * time.Second
	// Once everything is repaired, the time to work as before. The agent may have just
	// begun its longest delay, and a connection.
	recovery = 45 * time.Second
	calm     = 2 * time.Second
	// Added to a step now and then: longer than what detects a dead connection.
	outage = 35 * time.Second
	// How many failures are shown for each step.
	shown = 10
)

// step is a few faults at once.
type step struct {
	faults []fault
	delays []time.Duration
	hold   time.Duration
}

func (s step) String() string {
	names := make([]string, len(s.faults))
	for i, f := range s.faults {
		names[i] = f.name
	}
	return strings.Join(names, " + ")
}

// plan puts every fault once in each round, in a random order, by groups of one to three.
func plan(faults []fault, rounds int, seed uint64) []step {
	random := rand.New(rand.NewPCG(seed, 0))
	var steps []step
	for range rounds {
		waiting := slices.Clone(faults)
		random.Shuffle(len(waiting), func(i, j int) { waiting[i], waiting[j] = waiting[j], waiting[i] })
		for len(waiting) > 0 {
			var s step
			s, waiting = group(waiting, 1+random.IntN(3))
			for range s.faults {
				s.delays = append(s.delays, time.Duration(random.IntN(2000))*time.Millisecond)
			}
			s.hold = time.Duration(4000+random.IntN(4000)) * time.Millisecond
			if random.IntN(6) == 0 {
				s.hold += outage
			}
			steps = append(steps, s)
		}
	}
	return steps
}

// group takes the first faults that break different things, and returns the others.
func group(waiting []fault, size int) (step, []fault) {
	var s step
	var others []fault
	taken := map[string]bool{}
	for _, f := range waiting {
		if len(s.faults) == size || taken[f.place] {
			others = append(others, f)
			continue
		}
		taken[f.place] = true
		s.faults = append(s.faults, f)
	}
	return s, others
}

func configuration(round int) string {
	return fmt.Sprintf(`format: soaig/v1
workspace: %s
consumers: [{name: client}]
keys: [{name: client, consumer: client, sha256: %s}]
upstreams:
  - name: servers
    targets: [{host: services, port: 8081}, {host: services, port: 8082}]
    health_check: {interval: 1, timeout: 1}
services: [{name: servers, host: services, upstream: servers, connect_timeout: 500, read_timeout: 1500}]
routes:
  - {name: plain, service: servers, paths: [/plain]}
  - {name: inspected, service: servers, paths: [/inspected]}
  - {name: mapped, service: servers, paths: [/mapped]}
plugins:
  - {name: id, plugin: correlation-id}
  - {name: metrics, plugin: prometheus}
  - {name: key, plugin: key-auth}
  - {name: quota, plugin: rate-limiting, config: {shared: true, limits: [{window: second, limit: 1000000}]}}
  - {name: round, plugin: response-transformer, config: {headers: {set: {X-Round: "%d"}}}}
  - {name: logs, plugin: http-log, config: {url: "http://services:8083/"}}
  - {name: exchanges, plugin: fluent-bit, config: {url: "http://services:8083/"}}
  - {name: traces, plugin: opentelemetry, config: {endpoint: "http://services:8083/", sampling_ratio: 0.1}}
  - {name: firewall, plugin: waf, route: inspected, config: {mode: block, timeout: 1000}}
  - {name: filter, plugin: data-mapper, route: mapped, config: {response: {filter: "del(.secret)"}}}
`, workspace, sum([]byte(clientKey)), round)
}

func manage(method, path, body string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, admin+path, bytes.NewReader([]byte(body)))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+os.Getenv("SOAIG_ADMIN_TOKEN"))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	content, _ := io.ReadAll(response.Body)
	if response.StatusCode >= 300 {
		return response.StatusCode, fmt.Errorf("%s %s: %d %s", method, path, response.StatusCode, content)
	}
	return response.StatusCode, nil
}

func newWorld(o *orders) (*world, error) {
	w := &world{}
	var failures [10]error
	for i, name := range []string{"gateway", "gateway-2"} {
		var c container
		c, failures[i] = findContainer(name)
		w.gateways = append(w.gateways, c)
	}
	w.control, failures[2] = findContainer("control-plane")
	w.database, failures[3] = findContainer("postgres")
	w.valkey, failures[4] = findContainer("valkey")
	w.controlLink, failures[5] = newLink(":8005", "real-control-plane:8005")
	w.cacheLink, failures[6] = newLink(":6379", "real-valkey:6379")
	w.first, failures[7] = newService(":8081", o)
	w.second, failures[8] = newService(":8082", o)
	w.logs, failures[9] = newService(":8083", nil)
	return w, errors.Join(failures[:]...)
}

// drill runs the steps on a world under traffic.
type drill struct {
	*testing.T
	world   *world
	traffic *traffic
	round   int
	// refused is why the last change was not accepted, or nil.
	refused error
}

func (d *drill) change() {
	d.round++
	_, d.refused = manage("PUT", "/v1/workspaces/"+workspace+"/config", configuration(d.round))
}

// settled waits until every gateway has the last configuration that the control
// plane accepted, and every request passes.
func (d *drill) settled() (time.Duration, error) {
	start := time.Now()
	for ; time.Since(start) < recovery; time.Sleep(100 * time.Millisecond) {
		if d.refused != nil {
			d.change()
		} else if d.follows() && d.traffic.quietFor() > calm {
			return time.Since(start), nil
		}
	}
	if d.refused != nil {
		return 0, fmt.Errorf("the configuration cannot change: %w", d.refused)
	}
	state := []string{fmt.Sprintf("want round %d, last failure %s ago", d.round, d.traffic.quietFor())}
	for _, g := range d.world.gateways {
		round, _ := d.traffic.round.Load(g.service)
		state = append(state, fmt.Sprintf("%s has %v", g.service, round))
	}
	return 0, errors.New("still not repaired: " + strings.Join(state, ", "))
}

func (d *drill) follows() bool {
	for _, g := range d.world.gateways {
		if round, _ := d.traffic.round.Load(g.service); round != strconv.Itoa(d.round) {
			return false
		}
	}
	return true
}

// run breaks, waits, repairs, and checks that all is as before.
func (d *drill) run(s step) {
	var excuses []func(result) bool
	for _, f := range s.faults {
		if f.excuse != nil {
			excuses = append(excuses, f.excuse)
		}
	}
	d.traffic.allow(excuses)
	started := time.Now()
	for i, f := range s.faults {
		time.Sleep(s.delays[i])
		if err := f.begin(); err != nil {
			d.Fatalf("%s: %v", f.name, err)
		}
	}
	for ; time.Since(started) < s.hold; time.Sleep(changeEvery) {
		d.change() // refused while the control plane is broken
	}
	for _, f := range s.faults {
		if err := f.end(); err != nil {
			d.Fatalf("repairing %s: %v", f.name, err)
		}
	}
	took, err := d.settled()
	d.traffic.allow(nil)
	if err != nil {
		d.Error(err)
	} else {
		d.Logf("works as before after %s", took.Round(100*time.Millisecond))
	}
	d.report()
}

// report fails the test with what clients saw and nothing explains.
func (d *drill) report() {
	for _, c := range append(slices.Clone(d.world.gateways), d.world.control) {
		if killed, err := c.ranOutOfMemory(); err != nil || killed {
			d.Errorf("%s ran out of memory: %t %v", c.service, killed, err)
		}
	}
	failures := d.traffic.failures()
	for _, r := range failures[:min(len(failures), shown)] {
		d.Error(r)
	}
	if len(failures) > shown {
		d.Errorf("and %d more", len(failures)-shown)
	}
}

func seedFromEnv(t *testing.T) uint64 {
	text := os.Getenv("SOAIG_CHAOS_SEED")
	if text == "" {
		return rand.Uint64N(1_000_000)
	}
	seed, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return seed
}

func TestChaos(t *testing.T) {
	seed := seedFromEnv(t)
	rounds, err := strconv.Atoi(os.Getenv("SOAIG_CHAOS_ROUNDS"))
	if err != nil {
		t.Fatal(err)
	}
	o := &orders{times: map[string]int{}}
	w, err := newWorld(o)
	if err != nil {
		t.Fatal(err)
	}
	faults := slices.DeleteFunc(w.faults(), func(f fault) bool { return !strings.Contains(f.name, os.Getenv("SOAIG_CHAOS_ONLY")) })
	began := time.Now()
	if status, err := manage("POST", "/v1/workspaces", `{"name":"`+workspace+`"}`); err != nil && status != http.StatusConflict {
		t.Fatal(err)
	}
	d := &drill{T: t, world: w, traffic: &traffic{}}
	d.traffic.reset()
	// The gateways start without a configuration.
	d.traffic.allow([]func(result) bool{func(result) bool { return true }})
	for _, g := range w.gateways {
		d.traffic.run(t.Context(), g.service)
	}
	d.change()
	if _, err := d.settled(); err != nil {
		t.Fatal(err)
	}
	d.traffic.reset()

	steps := plan(faults, rounds, seed)
	t.Logf("seed %d, %d faults in %d steps", seed, len(faults), len(steps))
	for i, s := range steps {
		t.Run(fmt.Sprintf("%02d", i+1), func(t *testing.T) {
			t.Log(s)
			d.T = t
			d.run(s)
		})
	}
	d.T = t
	d.autopsy(began, o)
	if t.Failed() {
		t.Logf("to play the same faults again: ./start.sh test chaos %d %d", rounds, seed)
	}
}

// autopsy looks for what the clients could not see.
func (d *drill) autopsy(since time.Time, o *orders) {
	if ids := o.repeated(); len(ids) > 0 {
		d.Errorf("%d orders were sent twice to the servers, such as %s", len(ids), ids[0])
	}
	for _, c := range append(slices.Clone(d.world.gateways), d.world.control) {
		bugs, err := c.bugs(since)
		if err != nil {
			d.Error(err)
		}
		for _, line := range bugs[:min(len(bugs), shown)] {
			d.Error(line)
		}
	}
	d.Logf("requests: %v, of which %d failed because of a fault", d.traffic.total, d.traffic.excused)
}
