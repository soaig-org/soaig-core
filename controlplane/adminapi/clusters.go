package adminapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// visible returns what the caller may know of a cluster: an administrator,
// everything; the others, the workspaces that they read. Without any, the
// cluster does not exist for them.
func visible(c caller, cluster store.Cluster) (store.Cluster, bool) {
	if c.Administrator {
		return cluster, true
	}
	cluster.ServiceAccounts = nil
	cluster.Workspaces = slices.DeleteFunc(slices.Clone(cluster.Workspaces), func(name string) bool { return c.In(name) == "" })
	return cluster, len(cluster.Workspaces) > 0
}

// visibleClusters lists the clusters that the caller may know.
func (s *server) visibleClusters(ctx context.Context) ([]store.Cluster, error) {
	clusters, err := s.Store.Clusters(ctx)
	if err != nil {
		return nil, err
	}
	readable := []store.Cluster{}
	for _, cluster := range clusters {
		if seen, ok := visible(callerIn(ctx), cluster); ok {
			readable = append(readable, seen)
		}
	}
	return readable, nil
}

func (s *server) listClusters(w http.ResponseWriter, r *http.Request) error {
	clusters, err := s.visibleClusters(r.Context())
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"items": clusters})
	return nil
}

func (s *server) getCluster(w http.ResponseWriter, r *http.Request) error {
	cluster, err := s.Store.Cluster(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	seen, ok := visible(callerOf(r), cluster)
	if !ok {
		return store.ErrNotFound
	}
	reply(w, http.StatusOK, seen)
	return nil
}

func (s *server) putCluster(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	var body struct {
		Name            string    `json:"name"`
		Workspaces      *[]string `json:"workspaces"`
		ServiceAccounts []string  `json:"service_accounts"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !config.ValidName(name) || body.Name != "" && body.Name != name {
		return invalidField("name", "is not a valid name, or does not match the URL")
	}
	if body.Workspaces == nil {
		return invalidField("workspaces", "is required")
	}
	document := config.SnapshotCluster{Workspaces: *body.Workspaces, ServiceAccounts: body.ServiceAccounts}
	if err := s.checkCluster(r.Context(), document); err != nil {
		return err
	}
	saved, err := s.Store.PutCluster(r.Context(), name, document)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, saved)
	return nil
}

func (s *server) checkCluster(ctx context.Context, document config.SnapshotCluster) error {
	for i, workspace := range document.Workspaces {
		_, err := s.Store.Workspace(ctx, workspace)
		if errors.Is(err, store.ErrNotFound) {
			return invalidField(fmt.Sprintf("workspaces.%d", i), "does not exist")
		}
		if err != nil {
			return err
		}
	}
	for i, account := range document.ServiceAccounts {
		if namespace, name, _ := strings.Cut(account, ":"); namespace == "" || name == "" {
			return invalidField(fmt.Sprintf("service_accounts.%d", i), "must be namespace:name")
		}
	}
	return nil
}

func (s *server) deleteCluster(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteCluster(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
