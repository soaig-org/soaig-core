package adminapi

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// ref names an entity among all the workspaces.
type ref struct {
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
}

func (r ref) compare(other ref) int {
	return cmp.Or(cmp.Compare(r.Workspace, other.Workspace), cmp.Compare(r.Name, other.Name))
}

// serviceActivity is how a service answered lately.
type serviceActivity struct {
	ref
	State    string `json:"state"`
	Requests uint64 `json:"requests"`
	// Errors counts the answers with a 5xx status.
	Errors           uint64 `json:"errors"`
	LastErrorStatus  int    `json:"last_error_status,omitempty"`
	Targets          int    `json:"targets,omitempty"`
	UnhealthyTargets int    `json:"unhealthy_targets,omitempty"`
}

// add joins what another gateway saw. A target may only be out of reach from
// some gateways: the worst view is kept.
func (s *serviceActivity) add(other serviceActivity) {
	s.Requests += other.Requests
	s.Errors += other.Errors
	if other.LastErrorStatus != 0 {
		s.LastErrorStatus = other.LastErrorStatus
	}
	if s.Targets == 0 || other.UnhealthyTargets > s.UnhealthyTargets {
		s.Targets, s.UnhealthyTargets = other.Targets, other.UnhealthyTargets
	}
}

func (s *serviceActivity) state() string {
	switch {
	case s.Errors > 0 && s.Errors*2 >= s.Requests, s.Targets > 0 && s.UnhealthyTargets == s.Targets:
		return "error"
	case s.Errors > 0, s.UnhealthyTargets > 0:
		return "degraded"
	default:
		return "ok"
	}
}

// consumerActivity is a consumer that sent a request lately.
type consumerActivity struct {
	ref
	Services   []string  `json:"services"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

func (c *consumerActivity) add(service string, seenAt time.Time) {
	if !slices.Contains(c.Services, service) {
		c.Services = append(c.Services, service)
	}
	if seenAt.After(c.LastSeenAt) {
		c.LastSeenAt = seenAt
	}
}

// activityReport is written by dataplane/soaig/activity.lua.
type activityReport struct {
	Services  []serviceActivity `json:"services"`
	Consumers []struct {
		ref
		Service    string `json:"service"`
		LastSeenAt int64  `json:"last_seen_at"`
	} `json:"consumers"`
	MissingSecrets []ref `json:"missing_secrets"`
}

// activity joins the reports of the gateways.
type activity struct {
	services  map[ref]*serviceActivity
	consumers map[ref]*consumerActivity
	// secrets are the ones that at least one gateway needs and does not have.
	secrets map[ref]bool
}

// add keeps what a report says of the workspaces that allowed accepts.
func (a activity) add(report activityReport, allowed func(workspace string) bool) {
	for _, service := range report.Services {
		if !allowed(service.Workspace) {
			continue
		}
		if known := a.services[service.ref]; known != nil {
			known.add(service)
		} else {
			a.services[service.ref] = &service
		}
	}
	for _, use := range report.Consumers {
		if !allowed(use.Workspace) {
			continue
		}
		if a.consumers[use.ref] == nil {
			a.consumers[use.ref] = &consumerActivity{ref: use.ref}
		}
		a.consumers[use.ref].add(use.Service, time.Unix(use.LastSeenAt, 0).UTC())
	}
	for _, secret := range report.MissingSecrets {
		if allowed(secret.Workspace) {
			a.secrets[secret] = true
		}
	}
}

func (a activity) sorted() ([]*serviceActivity, []*consumerActivity) {
	services := slices.AppendSeq([]*serviceActivity{}, maps.Values(a.services))
	slices.SortFunc(services, func(x, y *serviceActivity) int { return x.compare(y.ref) })
	for _, service := range services {
		service.State = service.state()
	}
	consumers := slices.AppendSeq([]*consumerActivity{}, maps.Values(a.consumers))
	slices.SortFunc(consumers, func(x, y *consumerActivity) int { return x.compare(y.ref) })
	for _, consumer := range consumers {
		slices.Sort(consumer.Services)
	}
	return services, consumers
}

// serves tells whether a gateway of this cluster receives a workspace. One that
// is stolen must not speak for the others.
func serves(clusters []store.Cluster, cluster, workspace string) bool {
	return cluster == "" || slices.ContainsFunc(clusters, func(c store.Cluster) bool {
		return c.Name == cluster && slices.Contains(c.Workspaces, workspace)
	})
}

// joinReports gives add the last report of each gateway that is not silent, with
// the workspaces that it may speak of and that the caller may read.
func (s *server) joinReports(
	ctx context.Context, read func(context.Context) ([]store.Report, error), add func(latest store.Report, allowed func(string) bool) error,
) error {
	reports, err := read(ctx)
	if err != nil {
		return err
	}
	clusters, err := s.Store.Clusters(ctx)
	if err != nil {
		return err
	}
	c := callerIn(ctx)
	for _, latest := range reports {
		if s.silent(latest.LastSeenAt, latest.ReportPeriod) {
			continue
		}
		err := add(latest, func(workspace string) bool {
			return c.In(workspace) != "" && serves(clusters, latest.Cluster, workspace)
		})
		if err != nil {
			s.Logger.Warn("unreadable report of a data plane", "cluster", latest.Cluster, "error", err)
		}
	}
	return nil
}

// currentActivity joins what the gateways say of their activity.
func (s *server) currentActivity(ctx context.Context) (activity, error) {
	joined := activity{services: map[ref]*serviceActivity{}, consumers: map[ref]*consumerActivity{}, secrets: map[ref]bool{}}
	err := s.joinReports(ctx, s.Store.Activities, func(latest store.Report, allowed func(string) bool) error {
		var report activityReport
		if err := json.Unmarshal(latest.Content, &report); err != nil {
			return err
		}
		joined.add(report, allowed)
		return nil
	})
	return joined, err
}

func (s *server) getActivity(w http.ResponseWriter, r *http.Request) error {
	joined, err := s.currentActivity(r.Context())
	if err != nil {
		return err
	}
	services, consumers := joined.sorted()
	secrets := slices.AppendSeq([]ref{}, maps.Keys(joined.secrets))
	slices.SortFunc(secrets, ref.compare)
	reply(w, http.StatusOK, map[string]any{"services": services, "consumers": consumers, "missing_secrets": secrets})
	return nil
}
