package config

import "encoding/json"

// SnapshotFormat is the version of the document read by the gateway. It must
// match FORMAT in dataplane/soaig/snapshot.lua.
const SnapshotFormat = 1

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
}

// SnapshotService is a service in a snapshot. Upstream is an identifier.
type SnapshotService struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	ServiceSpec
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
	Plugin    string                     `json:"plugin"`
	Default   *SnapshotBinding           `json:"default,omitempty"`
	Consumers map[string]SnapshotBinding `json:"consumers,omitempty"`
}

// SnapshotBinding is the configuration of a plugin binding.
type SnapshotBinding struct {
	ID     string          `json:"id"`
	Config json.RawMessage `json:"config"`
}
