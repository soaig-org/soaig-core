package adminapi

import (
	"context"
	"net/http"
	"slices"
	"time"

	"golang.org/x/mod/semver"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// offlineAfter is three missed reports of a data plane.
const offlineAfter = 30 * time.Second

func (s *server) ready(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.Ping(r.Context()); err != nil {
		return &apiError{http.StatusServiceUnavailable, "database_unavailable", "The database does not answer."}
	}
	reply(w, http.StatusOK, map[string]string{"status": "ready"})
	return nil
}

func (s *server) getSnapshot(w http.ResponseWriter, r *http.Request) error {
	snapshot, err := s.Store.LatestSnapshot(r.Context())
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, snapshot)
	return nil
}

func (s *server) listPlugins(w http.ResponseWriter, _ *http.Request) error {
	reply(w, http.StatusOK, map[string]any{"items": s.Catalog.Plugins()})
	return nil
}

type dataPlane struct {
	store.DataPlane
	State string `json:"state"`
	// UpgradeNeeded is about the software, State about the configuration.
	UpgradeNeeded bool `json:"upgrade_needed"`
}

// silent tells whether a data plane missed its last reports.
func (s *server) silent(lastSeenAt time.Time) bool { return s.Now().Sub(lastSeenAt) > offlineAfter }

// state compares a data plane with the published snapshot.
func (s *server) state(node store.DataPlane, published uint64) string {
	switch {
	case s.silent(node.LastSeenAt):
		return "offline"
	case node.SnapshotVersion != published:
		return "outdated"
	default:
		return "healthy"
	}
}

// upgradeNeeded tells whether a data plane runs an older Soaig than this control
// plane. A silent one may be gone, or already replaced.
func (s *server) upgradeNeeded(node store.DataPlane) bool {
	// A version that cannot be read, such as the name of a branch, is not compared.
	running, wanted := "v"+node.AgentVersion, "v"+s.Version
	return !s.silent(node.LastSeenAt) && semver.IsValid(running) && semver.Compare(running, wanted) < 0
}

// visibleDataPlanes lists the data planes that the caller may know.
func (s *server) visibleDataPlanes(ctx context.Context) ([]store.DataPlane, error) {
	nodes, err := s.Store.DataPlanes(ctx)
	if err != nil {
		return nil, err
	}
	clusters, err := s.visibleClusters(ctx)
	if err != nil {
		return nil, err
	}
	hidden := func(node store.DataPlane) bool {
		return node.Cluster != "" && !slices.ContainsFunc(clusters, func(c store.Cluster) bool { return c.Name == node.Cluster })
	}
	return slices.DeleteFunc(nodes, hidden), nil
}

func (s *server) listDataPlanes(w http.ResponseWriter, r *http.Request) error {
	items, published, err := s.fleet(r.Context(), r.URL.Query().Get("cluster"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{
		"items": items, "snapshot_version": published, "control_plane_version": s.Version,
		"newer_release": s.NewerRelease(),
	})
	return nil
}

// fleet returns the data planes of a cluster, or of all of them, with the version of the
// configuration that they should have.
func (s *server) fleet(ctx context.Context, wanted string) ([]dataPlane, uint64, error) {
	nodes, err := s.visibleDataPlanes(ctx)
	if err != nil {
		return nil, 0, err
	}
	snapshot, err := s.Store.LatestSnapshot(ctx)
	if err != nil {
		return nil, 0, err
	}
	items := []dataPlane{}
	for _, node := range nodes {
		if wanted != "" && node.Cluster != wanted {
			continue
		}
		items = append(items, dataPlane{
			DataPlane: node, State: s.state(node, snapshot.Version), UpgradeNeeded: s.upgradeNeeded(node),
		})
	}
	return items, snapshot.Version, nil
}
