package adminapi

import (
	"net/http"
	"slices"
	"time"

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

func (s *server) listDataPlanes(w http.ResponseWriter, r *http.Request) error {
	nodes, err := s.Store.DataPlanes(r.Context())
	if err != nil {
		return err
	}
	snapshot, err := s.Store.LatestSnapshot(r.Context())
	if err != nil {
		return err
	}
	clusters, err := s.visibleClusters(r)
	if err != nil {
		return err
	}
	hidden := func(cluster string) bool {
		return cluster != "" && !slices.ContainsFunc(clusters, func(c store.Cluster) bool { return c.Name == cluster })
	}
	wanted := r.URL.Query().Get("cluster")
	items := []dataPlane{}
	for _, node := range nodes {
		if hidden(node.Cluster) || wanted != "" && node.Cluster != wanted {
			continue
		}
		items = append(items, dataPlane{DataPlane: node, State: s.state(node, snapshot.Version)})
	}
	reply(w, http.StatusOK, map[string]any{"items": items, "snapshot_version": snapshot.Version})
	return nil
}
