package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"time"

	"golang.org/x/mod/semver"

	"github.com/soaig-org/soaig-core/controlplane/mcp"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// The reports hold texts that a client of the gateways, or a gateway that was stolen,
// could choose. The tools only repeat what has the form of a name, an address, a version
// or an identifier.

type agentGateway struct {
	Name                 string    `json:"name"`
	Cluster              string    `json:"cluster,omitempty"`
	State                string    `json:"state"`
	Version              string    `json:"version,omitempty"`
	UpgradeNeeded        bool      `json:"upgrade_needed"`
	ConfigurationRefused bool      `json:"configuration_refused"`
	Saturated            bool      `json:"saturated"`
	BusiestWorkerCPU     float64   `json:"busiest_worker_cpu"`
	WorstEventLoopLag    float64   `json:"worst_event_loop_lag_seconds"`
	ConnectionsActive    int       `json:"connections_active"`
	ConnectionsLimit     int       `json:"connections_limit"`
	LastSeenAt           time.Time `json:"last_seen_at"`
}

func (s *server) agentFleet(ctx context.Context, a struct {
	Cluster string `json:"cluster"`
}) (any, error) {
	nodes, _, err := s.fleet(ctx, a.Cluster)
	gateways := make([]agentGateway, len(nodes))
	for i, node := range nodes {
		gateways[i] = gatewayForAgent(node)
	}
	return map[string]any{"control_plane_version": s.Version, "gateways": shortened(gateways)}, err
}

func gatewayForAgent(node dataPlane) agentGateway {
	load := loadOf(node)
	g := agentGateway{
		Name: node.Name, Cluster: node.Cluster, State: node.State, UpgradeNeeded: node.UpgradeNeeded,
		ConfigurationRefused: node.LastError != "", Saturated: load.Saturated,
		ConnectionsActive: load.ConnectionsActive, ConnectionsLimit: load.ConnectionsLimit, LastSeenAt: node.LastSeenAt,
	}
	if core := semver.Canonical("v" + node.AgentVersion); core != "" && semver.Prerelease(core) == "" {
		g.Version = core[1:]
	}
	for _, worker := range load.Workers {
		g.BusiestWorkerCPU, g.WorstEventLoopLag = max(g.BusiestWorkerCPU, worker.CPU), max(g.WorstEventLoopLag, worker.Lag)
	}
	return g
}

func (s *server) agentServices(ctx context.Context, a struct {
	OnlyFailing bool   `json:"only_failing"`
	Workspace   string `json:"workspace"`
}) (any, error) {
	if err := s.inWorkspace(ctx, a.Workspace); err != nil {
		return nil, err
	}
	joined, err := s.currentActivity(ctx)
	services, _ := joined.sorted()
	return shortened(slices.DeleteFunc(services, func(service *serviceActivity) bool {
		return !config.ValidName(service.Name) || a.Workspace != "" && service.Workspace != a.Workspace ||
			a.OnlyFailing && service.State == "ok"
	})), err
}

type attackArguments struct {
	Route     string `json:"route"`
	Workspace string `json:"workspace"`
}

func (a attackArguments) accepts(r routeRef) bool {
	return config.ValidName(r.Route) && (a.Route == "" || a.Route == r.Route) && (a.Workspace == "" || a.Workspace == r.Workspace)
}

type agentRule struct {
	routeRef
	// Rule is the number of a rule of OWASP, or the name of one of the administrator.
	Rule       any      `json:"rule"`
	Requests   uint64   `json:"requests"`
	LastSeenAt unixTime `json:"last_seen_at"`
}

type agentRequest struct {
	routeRef
	At        unixTime `json:"at"`
	RequestID string   `json:"request_id,omitempty"`
	Client    string   `json:"client,omitempty"`
	Refused   bool     `json:"refused"`
	Score     int      `json:"score"`
}

type agentBan struct {
	bannedClient
	Attacks   int      `json:"attacks"`
	BannedAt  unixTime `json:"banned_at"`
	ExpiresAt unixTime `json:"expires_at"`
}

func (s *server) agentAttacks(ctx context.Context, a attackArguments) (any, error) {
	if err := s.inWorkspace(ctx, a.Workspace); err != nil {
		return nil, err
	}
	joined, err := s.currentFindings(ctx)
	if err != nil {
		return nil, err
	}
	bans, err := s.sortedBans(ctx, a.Workspace)
	return map[string]any{
		"since":    s.findingsSince(),
		"counts":   shortened(countsForAgent(joined.sortedCounts(), a)),
		"rules":    shortened(rulesForAgent(joined.sortedRules(), a)),
		"requests": shortened(requestsForAgent(joined.latestRequests(), a)),
		"bans":     shortened(bansForAgent(bans, a)),
		"details":  "A person reads the paths and the fields in the portal, on the page /portal/security.",
	}, err
}

// countsForAgent starts with the current hour.
func countsForAgent(counts []findingCount, a attackArguments) []findingCount {
	kept := slices.DeleteFunc(counts, func(c findingCount) bool { return !a.accepts(c.routeRef) || !config.ValidName(c.Finding) })
	slices.Reverse(kept)
	return kept
}

func rulesForAgent(rules []*findingRule, a attackArguments) []agentRule {
	var kept []agentRule
	for _, r := range rules {
		if !a.accepts(r.routeRef) {
			continue
		}
		rule := agentRule{routeRef: r.routeRef, Rule: r.ID, Requests: r.Requests, LastSeenAt: r.LastSeenAt}
		if r.ID == 0 && config.ValidName(r.Name) {
			rule.Rule = r.Name
		}
		kept = append(kept, rule)
	}
	return kept
}

// Some gateways take the identifier of the request from the client.
var requestID = regexp.MustCompile(`^[0-9a-fA-F-]{16,64}$`)

func requestsForAgent(requests []findingRequest, a attackArguments) []agentRequest {
	var kept []agentRequest
	for _, r := range requests {
		if !a.accepts(r.routeRef) {
			continue
		}
		request := agentRequest{routeRef: r.routeRef, At: r.At, Refused: r.Refused, Score: r.Score}
		if requestID.MatchString(r.RequestID) {
			request.RequestID = r.RequestID
		}
		if address, err := netip.ParseAddr(r.Client); err == nil {
			request.Client = address.WithZone("").String()
		}
		kept = append(kept, request)
	}
	return kept
}

func bansForAgent(bans []ban, a attackArguments) []agentBan {
	var kept []agentBan
	for _, b := range bans {
		address, err := clientOf(b.Address)
		if err == nil && a.accepts(routeRef{b.Workspace, b.Route}) {
			kept = append(kept, agentBan{bannedClient{b.Workspace, address}, b.Attacks, b.BannedAt, b.ExpiresAt})
		}
	}
	return kept
}

type changeArguments struct {
	Limit     int    `json:"limit"`
	Workspace string `json:"workspace"`
}

type agentChange struct {
	At        time.Time     `json:"at"`
	Author    string        `json:"author"`
	Action    config.Action `json:"action"`
	Workspace *string       `json:"workspace,omitempty"`
	Kind      config.Kind   `json:"kind"`
	Name      string        `json:"name"`
	// Fields are the ones that an update changed.
	Fields []string `json:"fields,omitempty"`
}

const defaultChanges = 20

func (s *server) agentChanges(ctx context.Context, a changeArguments) (any, error) {
	if a.Limit == 0 {
		a.Limit = defaultChanges
	}
	if a.Limit < 1 || a.Limit > maxAgentItems {
		return nil, mcp.Refusal("limit must be between 1 and 100.")
	}
	filter := store.AuditFilter{Workspace: a.Workspace, Limit: a.Limit}
	if err := restrict(&filter, callerIn(ctx)); err != nil {
		return nil, err
	}
	entries, err := s.Store.Audit(ctx, filter)
	changes := make([]agentChange, len(entries))
	for i, e := range entries {
		changes[i] = agentChange{
			At: e.At, Author: safeName(e.Author), Action: e.Action, Workspace: e.Workspace, Kind: e.Kind, Name: safeName(e.Name),
		}
		if e.Action == config.ActionUpdate {
			changes[i].Fields = changedFields("", e.Before, e.After)
		}
	}
	return shortened(changes), err
}

// changedFields compares two documents. The settings of a plugin are one level deeper.
func changedFields(prefix string, before, after json.RawMessage) []string {
	var old, current map[string]json.RawMessage
	_ = json.Unmarshal(before, &old)
	_ = json.Unmarshal(after, &current)
	names := maps.Clone(current)
	if names == nil {
		names = map[string]json.RawMessage{}
	}
	maps.Copy(names, old)
	var fields []string
	for _, name := range slices.Sorted(maps.Keys(names)) {
		switch {
		case bytes.Equal(old[name], current[name]):
		case prefix == "" && name == "config":
			fields = append(fields, changedFields("config.", old[name], current[name])...)
		default:
			fields = append(fields, prefix+safeName(name))
		}
	}
	return fields
}

func (s *server) agentBudgets(ctx context.Context, a struct {
	Workspace string `json:"workspace"`
}) (any, error) {
	if err := s.inWorkspace(ctx, a.Workspace); err != nil {
		return nil, err
	}
	budgets, err := s.currentBudgets(ctx, a.Workspace, "")
	return shortened(slices.DeleteFunc(budgets, func(b tokenBudget) bool {
		return !config.ValidName(b.Consumer) || !config.ValidName(b.Window)
	})), err
}
