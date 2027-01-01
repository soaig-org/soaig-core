// Package config holds the configuration model: entities, their validation, the
// declarative format and the compiler that produces gateway snapshots. The
// control plane and the command line share it.
package config

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Kind is a type of entity.
type Kind string

// Kinds of entities, in dependency order.
const (
	KindUpstream Kind = "upstream"
	KindService  Kind = "service"
	KindRoute    Kind = "route"
	KindConsumer Kind = "consumer"
	KindKey      Kind = "key"
	KindPlugin   Kind = "plugin"
)

// Kinds lists every kind of entity.
var Kinds = []Kind{KindUpstream, KindService, KindRoute, KindConsumer, KindKey, KindPlugin}

// Plural returns the name of the collection in URLs and declarative files.
func (k Kind) Plural() string { return string(k) + "s" }

// KindFromPlural is the reverse of Plural.
func KindFromPlural(plural string) (Kind, bool) {
	kind := Kind(strings.TrimSuffix(plural, "s"))
	return kind, kind.Plural() == plural && slices.Contains(Kinds, kind)
}

// Entity is a named object of a workspace. Spec is the validated document, with
// its defaults filled in.
type Entity struct {
	ID        string
	Workspace string
	Kind      Kind
	Name      string
	Spec      json.RawMessage
	CreatedAt time.Time
	UpdatedAt time.Time
	// ProvidedBy is the name of the plugin that brings this entity, see Provided. Empty
	// for what people wrote.
	ProvidedBy string `db:"-"`
}

// Problem is one reason why a configuration is rejected.
type Problem struct {
	// Entity is written "kind/name", empty when the problem is not about one.
	Entity  string `json:"entity,omitempty"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

// ValidationError groups every problem found, so that they can be fixed at once.
type ValidationError struct {
	Problems []Problem
}

func (e *ValidationError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		line := p.Message
		if p.Path != "" {
			line = p.Path + ": " + line
		}
		if p.Entity != "" {
			line = p.Entity + ": " + line
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

// ServiceSpec is the document of a service.
type ServiceSpec struct {
	Name string `json:"name"`
	// A pointer, because the documents saved before this field are enabled.
	Enabled        *bool  `json:"enabled,omitempty"`
	Protocol       string `json:"protocol"`
	Host           string `json:"host"`
	Port           int    `json:"port,omitempty"`
	Path           string `json:"path"`
	Upstream       string `json:"upstream,omitempty"`
	Retries        int    `json:"retries"`
	ConnectTimeout int    `json:"connect_timeout"`
	WriteTimeout   int    `json:"write_timeout"`
	ReadTimeout    int    `json:"read_timeout"`
	MaxBodySize    int64  `json:"max_body_size,omitempty"`
	// ClientCertificate is the name of the one that the gateways show to the service.
	ClientCertificate string `json:"client_certificate,omitempty"`
	// Authorities are the ones of the service, in PEM, in place of the public ones.
	Authorities string `json:"authorities,omitempty"`
	// WorkspaceAuthority adds the ones that sign for the servers of the workspace. Only the
	// control plane knows them, see Snapshot.Trust.
	WorkspaceAuthority bool `json:"workspace_authority,omitempty"`
}

// RouteSpec is the document of a route. What it leaves out of the retries and
// the timeouts comes from its service.
type RouteSpec struct {
	Name string `json:"name"`
	// A pointer, because the documents saved before this field are enabled.
	Enabled      *bool               `json:"enabled,omitempty"`
	Service      string              `json:"service"`
	Hosts        []string            `json:"hosts,omitempty"`
	Paths        []string            `json:"paths,omitempty"`
	PathType     string              `json:"path_type,omitempty"`
	Methods      []string            `json:"methods,omitempty"`
	Schemes      []string            `json:"schemes,omitempty"`
	Headers      map[string][]string `json:"headers,omitempty"`
	Priority     int                 `json:"priority"`
	StripPath    bool                `json:"strip_path"`
	PreserveHost bool                `json:"preserve_host"`
	// A pointer, because 0 turns the retries of the service off.
	Retries        *int `json:"retries,omitempty"`
	ConnectTimeout int  `json:"connect_timeout,omitempty"`
	WriteTimeout   int  `json:"write_timeout,omitempty"`
	ReadTimeout    int  `json:"read_timeout,omitempty"`
}

// Target is an address of an upstream.
type Target struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Weight int    `json:"weight"`
}

// HealthCheck describes the requests that tell which targets work.
type HealthCheck struct {
	Protocol       string `json:"protocol"`
	Host           string `json:"host,omitempty"`
	Path           string `json:"path"`
	Interval       int    `json:"interval"`
	Timeout        int    `json:"timeout"`
	HealthyAfter   int    `json:"healthy_after"`
	UnhealthyAfter int    `json:"unhealthy_after"`
	// Authorities and Revocations come from the services of the upstream, see trustTargets.
	Authorities string `json:"authorities,omitempty"`
	Revocations string `json:"revocations,omitempty"`
}

// UpstreamSpec is the document of an upstream.
type UpstreamSpec struct {
	Name         string       `json:"name"`
	Targets      []Target     `json:"targets"`
	Balancing    string       `json:"balancing,omitempty"`
	KeepSessions bool         `json:"keep_sessions,omitempty"`
	HealthCheck  *HealthCheck `json:"health_check,omitempty"`
}

// ConsumerSpec is the document of a consumer.
type ConsumerSpec struct {
	Name     string   `json:"name"`
	CustomID string   `json:"custom_id,omitempty"`
	Groups   []string `json:"groups,omitempty"`
}

// KeySpec is the document of an API key.
type KeySpec struct {
	Name      string     `json:"name"`
	Consumer  string     `json:"consumer"`
	SHA256    string     `json:"sha256"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// PluginSpec is the document of a plugin binding.
type PluginSpec struct {
	Name     string `json:"name"`
	Plugin   string `json:"plugin"`
	Enabled  bool   `json:"enabled"`
	Priority int    `json:"priority,omitempty"`
	Service  string `json:"service,omitempty"`
	Route    string `json:"route,omitempty"`
	Consumer string `json:"consumer,omitempty"`
	// Paths and Hosts are those of the route that the plugin brings.
	Paths  []string        `json:"paths,omitempty"`
	Hosts  []string        `json:"hosts,omitempty"`
	Config json.RawMessage `json:"config"`
}

// ref names what a person must change to fix the entity.
func (e Entity) ref() string {
	if e.ProvidedBy != "" {
		return fmt.Sprintf("%s/%s", KindPlugin, e.ProvidedBy)
	}
	return fmt.Sprintf("%s/%s", e.Kind, e.Name)
}

// compareEntities orders entities by workspace, kind and name, then puts what people
// wrote before what a plugin brings.
func compareEntities(a, b Entity) int {
	return cmp.Or(strings.Compare(a.Workspace, b.Workspace), strings.Compare(string(a.Kind), string(b.Kind)),
		strings.Compare(a.Name, b.Name), strings.Compare(a.ProvidedBy, b.ProvidedBy))
}
