package adminapi

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

const (
	// The gateways count by hour, over this many hours with the current one.
	findingHours = 24
	// Requests shown for each route, as in dataplane/soaig/findings.lua.
	maxFindingRequests = 20
)

// routeRef names a route among all the workspaces.
type routeRef struct {
	Workspace string `json:"workspace"`
	Route     string `json:"route"`
}

func (r routeRef) compare(other routeRef) int {
	return cmp.Or(cmp.Compare(r.Workspace, other.Workspace), cmp.Compare(r.Route, other.Route))
}

// unixTime is written in seconds by the gateways, and as a date by the API.
type unixTime struct{ time.Time }

func (t *unixTime) UnmarshalJSON(text []byte) error {
	var seconds int64
	err := json.Unmarshal(text, &seconds)
	t.Time = time.Unix(seconds, 0).UTC()
	return err
}

// findingKind is what a count is about.
type findingKind struct {
	routeRef
	// At is the start of the hour.
	At      unixTime `json:"at"`
	Finding string   `json:"finding"`
	Refused bool     `json:"refused"`
}

type findingCount struct {
	findingKind
	Requests uint64 `json:"requests"`
}

// matchedRule names a rule of a plugin. A rule of the administrator has a name
// instead of a number.
type matchedRule struct {
	ID   int    `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// countryFinding is what a count by country is about, all the hours together.
type countryFinding struct {
	routeRef
	Country string `json:"country"`
	Finding string `json:"finding"`
	Refused bool   `json:"refused"`
}

type countryCount struct {
	countryFinding
	Requests uint64 `json:"requests"`
}

type findingRuleKey struct {
	routeRef
	matchedRule
	PluginID string `json:"plugin_id"`
}

// findingRule is a rule that matched, with one of the fields where it did.
type findingRule struct {
	findingRuleKey
	Message    string   `json:"message,omitempty"`
	Field      string   `json:"field,omitempty"`
	Requests   uint64   `json:"requests"`
	LastSeenAt unixTime `json:"last_seen_at"`
}

// findingRequest is a suspicious request, without any value that the client sent
// apart from its path.
type findingRequest struct {
	routeRef
	PluginID  string   `json:"plugin_id"`
	At        unixTime `json:"at"`
	RequestID string   `json:"request_id"`
	Method    string   `json:"method"`
	Path      string   `json:"path"`
	Client    string   `json:"client"`
	Country   string   `json:"country,omitempty"`
	Consumer  string   `json:"consumer,omitempty"`
	Finding   string   `json:"finding"`
	Refused   bool     `json:"refused"`
	Score     int      `json:"score"`
	Rules     []struct {
		matchedRule
		Message string   `json:"message,omitempty"`
		Fields  []string `json:"fields"`
	} `json:"rules"`
}

// findingsReport is written by dataplane/soaig/findings.lua.
type findingsReport struct {
	Counts    []findingCount   `json:"counts"`
	Countries []countryCount   `json:"countries"`
	Rules     []findingRule    `json:"rules"`
	Requests  []findingRequest `json:"requests"`
}

// findings joins the reports of the gateways.
type findings struct {
	counts    map[findingKind]uint64
	countries map[countryFinding]uint64
	rules     map[findingRuleKey]*findingRule
	requests  []findingRequest
}

// add keeps what a report says of the workspaces that allowed accepts.
func (f *findings) add(report findingsReport, allowed func(workspace string) bool) {
	for _, count := range report.Counts {
		if allowed(count.Workspace) {
			f.counts[count.findingKind] += count.Requests
		}
	}
	for _, count := range report.Countries {
		if allowed(count.Workspace) {
			f.countries[count.countryFinding] += count.Requests
		}
	}
	f.addRules(report.Rules, allowed)
	for _, request := range report.Requests {
		if allowed(request.Workspace) {
			f.requests = append(f.requests, request)
		}
	}
}

func (f *findings) addRules(rules []findingRule, allowed func(workspace string) bool) {
	for _, rule := range rules {
		if !allowed(rule.Workspace) {
			continue
		}
		known := f.rules[rule.findingRuleKey]
		if known == nil {
			f.rules[rule.findingRuleKey] = &rule
			continue
		}
		requests := known.Requests + rule.Requests
		if rule.LastSeenAt.After(known.LastSeenAt.Time) {
			*known = rule
		}
		known.Requests = requests
	}
}

func (f *findings) sortedCounts() []findingCount {
	counts := []findingCount{}
	for kind, requests := range f.counts {
		counts = append(counts, findingCount{kind, requests})
	}
	slices.SortFunc(counts, func(x, y findingCount) int {
		return cmp.Or(x.At.Compare(y.At.Time), x.compare(y.routeRef), cmp.Compare(x.Finding, y.Finding),
			cmp.Compare(strconv.FormatBool(x.Refused), strconv.FormatBool(y.Refused)))
	})
	return counts
}

// sortedCountries starts with the largest counts.
func (f *findings) sortedCountries() []countryCount {
	counts := []countryCount{}
	for kind, requests := range f.countries {
		counts = append(counts, countryCount{kind, requests})
	}
	slices.SortFunc(counts, func(x, y countryCount) int {
		return cmp.Or(cmp.Compare(y.Requests, x.Requests), cmp.Compare(x.Country, y.Country), x.compare(y.routeRef),
			cmp.Compare(x.Finding, y.Finding), cmp.Compare(strconv.FormatBool(x.Refused), strconv.FormatBool(y.Refused)))
	})
	return counts
}

// sortedRules starts with the rules that matched the most requests.
func (f *findings) sortedRules() []*findingRule {
	rules := slices.AppendSeq([]*findingRule{}, maps.Values(f.rules))
	slices.SortFunc(rules, func(x, y *findingRule) int {
		return cmp.Or(cmp.Compare(y.Requests, x.Requests), x.compare(y.routeRef), cmp.Compare(x.ID, y.ID), cmp.Compare(x.Name, y.Name))
	})
	return rules
}

// latestRequests keeps the last requests of each route, whatever the number of
// gateways.
func (f *findings) latestRequests() []findingRequest {
	slices.SortStableFunc(f.requests, func(x, y findingRequest) int { return y.At.Compare(x.At.Time) })
	latest, kept := []findingRequest{}, map[routeRef]int{}
	for _, request := range f.requests {
		if kept[request.routeRef] < maxFindingRequests {
			kept[request.routeRef]++
			latest = append(latest, request)
		}
	}
	return latest
}

// currentFindings joins what the gateways found suspicious.
func (s *server) currentFindings(ctx context.Context) (findings, error) {
	joined := findings{
		counts:    map[findingKind]uint64{},
		countries: map[countryFinding]uint64{},
		rules:     map[findingRuleKey]*findingRule{},
	}
	err := s.joinReports(ctx, s.Store.Findings, func(latest store.Report, allowed func(string) bool) error {
		var report findingsReport
		if err := json.Unmarshal(latest.Content, &report); err != nil {
			return err
		}
		joined.add(report, allowed)
		return nil
	})
	return joined, err
}

// findingsSince is the start of the first hour that the gateways remember.
func (s *server) findingsSince() time.Time {
	return s.Now().UTC().Truncate(time.Hour).Add(-(findingHours - 1) * time.Hour)
}

func (s *server) getFindings(w http.ResponseWriter, r *http.Request) error {
	joined, err := s.currentFindings(r.Context())
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{
		"since":     s.findingsSince(),
		"counts":    joined.sortedCounts(),
		"countries": joined.sortedCountries(),
		"rules":     joined.sortedRules(),
		"requests":  joined.latestRequests(),
	})
	return nil
}
