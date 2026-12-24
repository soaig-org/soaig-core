package status

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// days is the length of the history, today included.
const days = 30

// maxServices is far above what a workspace has.
const maxServices = 10000

type state string

const (
	operational state = "ok"
	down        state = "down"
	stopped     state = "stopped"
	// unknown: no gateway reports. It may still serve, and only the control plane be cut.
	unknown state = "unknown"
)

// facts is what the control plane knows about a workspace.
type facts struct {
	now      time.Time
	services map[string]config.Entity
	failures []store.Problem
	// silences are the times when no gateway of the workspace reported.
	silences spans
	watched  spans
}

// service is the state and the past of a service.
type service struct {
	name  string
	state state
	// outages are the times when it failed.
	outages spans
	// known are the times when its state was known.
	known spans
}

func gather(ctx context.Context, s Store, workspace string, now time.Time) (facts, error) {
	f := facts{now: now, services: map[string]config.Entity{}}
	since := now.Add(-store.HistoryRetention)
	services, err := s.List(ctx, workspace, config.KindService, "", maxServices)
	if err != nil {
		return f, err
	}
	for _, entity := range services {
		f.services[entity.Name] = entity
	}
	if f.failures, err = s.ProblemsSince(ctx, monitoring.ServiceFailing, workspace, since); err != nil {
		return f, err
	}
	if f.silences, err = silences(ctx, s, workspace, span{since, now}); err != nil {
		return f, err
	}
	hours, err := s.WatchedHours(ctx)
	var watched []span
	for _, hour := range hours {
		watched = append(watched, span{hour, hour.Add(time.Hour)})
	}
	f.watched = both(union(watched), spans{{since, now}})
	return f, err
}

// silences are the times when every cluster that serves the workspace was silent.
func silences(ctx context.Context, s Store, workspace string, whole span) (spans, error) {
	serving, err := servingClusters(ctx, s, workspace)
	if err != nil {
		return nil, err
	}
	problems, err := s.ProblemsSince(ctx, monitoring.ClusterDown, "", whole.from)
	silent := spans{whole}
	for _, cluster := range serving {
		var periods []span
		for _, p := range problems {
			if p.Cluster == cluster {
				periods = append(periods, periodOf(p, whole.to))
			}
		}
		silent = both(silent, union(periods))
	}
	return silent, err
}

// servingClusters names the clusters with gateways that serve the workspace. The gateways
// without cluster serve them all.
func servingClusters(ctx context.Context, s Store, workspace string) ([]string, error) {
	clusters, err := s.Clusters(ctx)
	if err != nil {
		return nil, err
	}
	nodes, err := s.DataPlanes(ctx)
	var names []string
	for _, node := range nodes {
		serves := node.Cluster == "" || slices.ContainsFunc(clusters, func(c store.Cluster) bool {
			return c.Name == node.Cluster && slices.Contains(c.Workspaces, workspace)
		})
		if serves && !slices.Contains(names, node.Cluster) {
			names = append(names, node.Cluster)
		}
	}
	return names, err
}

func periodOf(p store.Problem, now time.Time) span {
	if p.ClosedAt == nil {
		return span{p.FirstSeenAt, now}
	}
	return span{p.FirstSeenAt, p.LastSeenAt}
}

// describe returns false for a service that was deleted.
func (f facts) describe(public store.PublicService) (service, bool) {
	entity, exists := f.services[public.Service]
	if !exists {
		return service{}, false
	}
	s := service{name: public.Name, state: operational}
	var outages []span
	for _, p := range f.failures {
		if p.Object == public.Service {
			outages = append(outages, periodOf(p, f.now))
			if p.ClosedAt == nil {
				s.state = down
			}
		}
	}
	s.outages = union(outages)
	s.known = both(without(f.watched, f.silences), spans{{entity.CreatedAt, f.now}})
	if last := len(f.silences) - 1; last >= 0 && f.silences[last].to.Equal(f.now) {
		s.state = unknown
	}
	if !isEnabled(entity.Spec) {
		s.state = stopped
	}
	return s, true
}

func isEnabled(spec json.RawMessage) bool {
	var document struct {
		Enabled *bool `json:"enabled"`
	}
	_ = json.Unmarshal(spec, &document) // validated before it was saved
	return document.Enabled == nil || *document.Enabled
}

// availability is the share of the known time without outage. It is false when nothing is
// known.
func (s service) availability(period spans) (float64, bool) {
	known := both(s.known, period)
	if len(known) == 0 {
		return 0, false
	}
	return 1 - float64(both(known, s.outages).total())/float64(known.total()), true
}
