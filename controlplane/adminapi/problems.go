package adminapi

import (
	"context"
	"net/http"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

// problem is what the API says of a problem.
type problem struct {
	store.Problem
	Family string `json:"family"`
}

func described(p store.Problem) problem { return problem{p, monitoring.Family(p.Kind)} }

// maySee returns the test that a problem passes when the caller may know it: they read
// its workspace, or one of those of its cluster. What concerns the control plane itself is
// for the administrators.
func (s *server) maySee(ctx context.Context) (func(store.Problem) bool, error) {
	c := callerIn(ctx)
	clusters, err := s.visibleClusters(ctx)
	return func(p store.Problem) bool {
		switch {
		case c.Administrator:
			return true
		case monitoring.OfPlatform(p.Kind):
			return false
		case p.Workspace != "":
			return c.In(p.Workspace) != "" && (!p.OfEarlierWorkspace || c.ReadsAll())
		default:
			return p.Cluster == "" || slices.ContainsFunc(clusters, func(known store.Cluster) bool { return known.Name == p.Cluster })
		}
	}, err
}

// visibleProblems lists the problems that the caller may know, with those that ended when
// closed is true. Without monitoring, what an earlier one left says nothing of now.
func (s *server) visibleProblems(ctx context.Context, closed bool) ([]problem, error) {
	items := []problem{}
	if !s.Monitoring {
		return items, nil
	}
	allowed, err := s.maySee(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.Store.Problems(ctx, closed)
	for _, p := range all {
		if allowed(p) {
			items = append(items, described(p))
		}
	}
	return items, err
}

func (s *server) listProblems(w http.ResponseWriter, r *http.Request) error {
	state := r.URL.Query().Get("state")
	if !slices.Contains([]string{"", "open", "all"}, state) {
		return &apiError{http.StatusBadRequest, "bad_request", "state must be open or all."}
	}
	items, err := s.visibleProblems(r.Context(), state == "all")
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"monitoring": s.Monitoring, "items": items})
	return nil
}
