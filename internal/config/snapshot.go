package config

import (
	"encoding/json"
	"maps"
	"slices"
)

// SnapshotFormat is the version of the document read by the gateway. It must
// match FORMAT in dataplane/soaig/snapshot.lua.
const SnapshotFormat = 4

// Formats of the documents that an older gateway reads too.
const (
	firstFormat     = 1
	mutualTLSFormat = 2 // without revocations
	clientsFormat   = 3 // with those of the clients only
)

// DefaultWorkspace always exists. Its plugins without scope also run on requests
// that match no route.
const DefaultWorkspace = "default"

// Snapshot is a complete configuration with every reference resolved, so that a
// gateway only reads tables while it serves requests.
type Snapshot struct {
	Format        int                                    `json:"format"`
	Version       uint64                                 `json:"version"`
	Services      []SnapshotService                      `json:"services"`
	Upstreams     map[string]UpstreamSpec                `json:"upstreams"`
	Routes        []SnapshotRoute                        `json:"routes"`
	Consumers     map[string]SnapshotConsumer            `json:"consumers"`
	Credentials   map[string]map[string]SnapshotIdentity `json:"credentials"`
	GlobalPlugins []SnapshotPlugin                       `json:"global_plugins"`
	// InstalledPlugins are the ones that the gateways receive from the control plane.
	InstalledPlugins map[string]SnapshotPackage `json:"installed_plugins,omitempty"`
	// LiftedBans are the clients that the gateways must not refuse any more.
	LiftedBans []SnapshotLiftedBan `json:"lifted_bans,omitempty"`
	// CostBudgets are the ones that stop the calls once they are spent.
	CostBudgets []SnapshotCostBudget `json:"cost_budgets,omitempty"`
	// ConsumerCostBudgets are the ones that each consumer has for itself. An older gateway
	// does not read them, and would take them for the budget of all in CostBudgets.
	ConsumerCostBudgets []SnapshotCostBudget `json:"consumer_cost_budgets,omitempty"`
	// ClientAuthorities are the ones of the workspaces that check their clients.
	ClientAuthorities map[string]string `json:"client_authorities,omitempty"`
	// ClientRevocations are the certificates that these authorities revoked.
	ClientRevocations map[string]string `json:"client_revocations,omitempty"`
	// Clusters tells the control plane what each cluster may receive. Restrict
	// removes it.
	Clusters map[string]SnapshotCluster `json:"clusters,omitempty"`
}

// SnapshotPackage is a plugin that is not in the image of the gateway.
type SnapshotPackage struct {
	Version string `json:"version"`
	// SHA256 is the hash of its archive for each platform, see internal/marketplace.
	SHA256 map[string]string `json:"sha256,omitempty"`
	// Uploaded is the hash of the archive when an administrator sent it. Nobody signed it:
	// a gateway refuses it unless its operator accepts such plugins.
	Uploaded string `json:"uploaded,omitempty"`
}

// KeepUsedUploads removes the uploaded plugins that no route needs, so that only the
// gateways that run one have to accept it.
func (s *Snapshot) KeepUsedUploads() {
	used := map[string]bool{}
	mark := func(plugins []SnapshotPlugin) {
		for _, p := range plugins {
			used[p.Plugin] = true
		}
	}
	mark(s.GlobalPlugins)
	for _, route := range s.Routes {
		mark(route.Plugins)
	}
	maps.DeleteFunc(s.InstalledPlugins, func(name string, p SnapshotPackage) bool { return p.Uploaded != "" && !used[name] })
}

// SnapshotLiftedBan ends the bans of a client that began at this time or before.
type SnapshotLiftedBan struct {
	Workspace string `json:"workspace"`
	Address   string `json:"address"`
	// LiftedAt is in Unix seconds.
	LiftedAt int64 `json:"lifted_at"`
}

// SnapshotCostBudget is what the calls of a workspace may cost in a month: all of them, or
// those of a service, a route or a consumer, named by their identifiers.
type SnapshotCostBudget struct {
	ID        string  `json:"id"`
	Workspace string  `json:"workspace"`
	Service   string  `json:"service,omitempty"`
	Route     string  `json:"route,omitempty"`
	Consumer  string  `json:"consumer,omitempty"`
	Currency  string  `json:"currency"`
	Budget    float64 `json:"budget"`
	// Except names the consumers that have another budget, when each one has its own.
	Except []string `json:"except,omitempty"`
}

// SnapshotCluster is a group of gateways that serve some workspaces.
type SnapshotCluster struct {
	Workspaces []string `json:"workspaces"`
	// ServiceAccounts are the Kubernetes accounts of its pods, as "namespace:name".
	ServiceAccounts []string `json:"service_accounts,omitempty"`
}

// Restrict returns what a cluster may receive: the content of its workspaces and
// nothing else. A cluster that nobody declared receives an empty configuration.
func (s *Snapshot) Restrict(cluster string) *Snapshot {
	workspaces := s.Clusters[cluster].Workspaces
	foreign := func(workspace string) bool { return !slices.Contains(workspaces, workspace) }
	budgetsOf := func(all []SnapshotCostBudget) []SnapshotCostBudget {
		return slices.DeleteFunc(slices.Clone(all), func(v SnapshotCostBudget) bool { return foreign(v.Workspace) })
	}
	restricted := &Snapshot{
		Version:          s.Version,
		Services:         slices.DeleteFunc(slices.Clone(s.Services), func(v SnapshotService) bool { return foreign(v.Workspace) }),
		Upstreams:        map[string]UpstreamSpec{},
		Routes:           slices.DeleteFunc(slices.Clone(s.Routes), func(v SnapshotRoute) bool { return foreign(v.Workspace) }),
		Consumers:        maps.Clone(s.Consumers),
		Credentials:      map[string]map[string]SnapshotIdentity{},
		GlobalPlugins:    s.GlobalPlugins,
		InstalledPlugins: maps.Clone(s.InstalledPlugins),
		LiftedBans:       slices.DeleteFunc(slices.Clone(s.LiftedBans), func(v SnapshotLiftedBan) bool { return foreign(v.Workspace) }),
		CostBudgets:      budgetsOf(s.CostBudgets),

		ConsumerCostBudgets: budgetsOf(s.ConsumerCostBudgets),
		ClientAuthorities:   maps.Clone(s.ClientAuthorities),
		ClientRevocations:   maps.Clone(s.ClientRevocations),
	}
	maps.DeleteFunc(restricted.ClientAuthorities, func(workspace, _ string) bool { return foreign(workspace) })
	maps.DeleteFunc(restricted.ClientRevocations, func(workspace, _ string) bool { return foreign(workspace) })
	restricted.chooseFormat()
	for _, service := range restricted.Services {
		if upstream, used := s.Upstreams[service.Upstream]; used {
			restricted.Upstreams[service.Upstream] = upstream
		}
	}
	maps.DeleteFunc(restricted.Consumers, func(_ string, v SnapshotConsumer) bool { return foreign(v.Workspace) })
	for plugin, credentials := range s.Credentials {
		restricted.Credentials[plugin] = maps.Clone(credentials)
		maps.DeleteFunc(restricted.Credentials[plugin], func(_ string, v SnapshotIdentity) bool {
			_, found := restricted.Consumers[v.Consumer]
			return !found
		})
	}
	if foreign(DefaultWorkspace) {
		restricted.GlobalPlugins = []SnapshotPlugin{}
	}
	restricted.KeepUsedUploads()
	return restricted
}

// SnapshotService is a service in a snapshot. Upstream is an identifier.
type SnapshotService struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	ServiceSpec
	// Revocations are the certificates that the authorities of the servers revoked, in PEM.
	Revocations string `json:"revocations,omitempty"`
}

// SnapshotRoute is a route with its plugins resolved. Service is an identifier.
type SnapshotRoute struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	RouteSpec
	Plugins []SnapshotPlugin `json:"plugins,omitempty"`
}

// SnapshotConsumer is a consumer in a snapshot.
type SnapshotConsumer struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	ConsumerSpec
}

// SnapshotIdentity links a credential to its consumer.
type SnapshotIdentity struct {
	Name     string `json:"name"`
	Consumer string `json:"consumer"`
	// ExpiresAt is in Unix seconds.
	ExpiresAt int64 `json:"expires_at,omitempty"`
}

// SnapshotPlugin is a plugin to run on a route: the configuration that applies
// by default, and the ones that replace it for some consumers.
type SnapshotPlugin struct {
	Plugin string `json:"plugin"`
	// Priority takes the place of the one of the plugin.
	Priority  int                        `json:"priority,omitempty"`
	Default   *SnapshotBinding           `json:"default,omitempty"`
	Consumers map[string]SnapshotBinding `json:"consumers,omitempty"`
}

// SnapshotBinding is the configuration of a plugin binding.
type SnapshotBinding struct {
	ID     string          `json:"id"`
	Config json.RawMessage `json:"config"`
}
