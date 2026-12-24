package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

func noWorkspace(name string) *apiError {
	return notFound(fmt.Sprintf("The workspace %q does not exist.", name))
}

// requireWorkspace names the missing workspace, which is not the object that the
// URL designates.
func (s *server) requireWorkspace(ctx context.Context, name string) error {
	_, err := s.Store.Workspace(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return noWorkspace(name)
	}
	return err
}

func (s *server) listWorkspaces(w http.ResponseWriter, r *http.Request) error {
	workspaces, err := s.Store.Workspaces(r.Context())
	if err != nil {
		return err
	}
	c := callerOf(r)
	readable := slices.DeleteFunc(workspaces, func(workspace store.Workspace) bool { return c.In(workspace.Name) == "" })
	reply(w, http.StatusOK, map[string]any{"items": readable})
	return nil
}

func (s *server) createWorkspace(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Name string `json:"name"`
		store.Limits
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !config.ValidName(body.Name) {
		return invalidField("name", "is not a valid name")
	}
	if err := s.validateLimits(r.Context(), body.Limits); err != nil {
		return err
	}
	workspace, err := s.Store.CreateWorkspace(r.Context(), body.Name, body.Limits)
	if err != nil {
		return err
	}
	reply(w, http.StatusCreated, workspace)
	return nil
}

// limitsDocument is raw, because a missing list must not be read as the end of the
// limit.
type limitsDocument struct {
	Name    string          `json:"name"`
	Hosts   json.RawMessage `json:"hosts"`
	Plugins json.RawMessage `json:"plugins"`
}

// change replaces the limits that the document names, and keeps the others.
func (d *limitsDocument) change(limits *store.Limits) error {
	if d.Hosts != nil && json.Unmarshal(d.Hosts, &limits.Hosts) != nil {
		return invalidField("hosts", "must be a list of hosts, or null for no limit")
	}
	if d.Plugins != nil && json.Unmarshal(d.Plugins, &limits.Plugins) != nil {
		return invalidField("plugins", "must be a list of plugins, or null for no limit")
	}
	return nil
}

func (s *server) putWorkspace(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("workspace")
	var body limitsDocument
	if err := decode(r, &body); err != nil {
		return err
	}
	if body.Name != "" && body.Name != name {
		return invalidField("name", "does not match the URL")
	}
	if body.Hosts == nil && body.Plugins == nil {
		return invalidField("hosts", "is required, unless plugins is there: a list, or null for no limit")
	}
	var given store.Limits
	if err := body.change(&given); err != nil {
		return err
	}
	if err := s.validateLimits(r.Context(), given); err != nil {
		return err
	}
	workspace, err := s.Store.LimitWorkspace(r.Context(), name, func(limits *store.Limits) {
		_ = body.change(limits) // it was read once already
	})
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, workspace)
	return nil
}

func (s *server) validateLimits(ctx context.Context, limits store.Limits) error {
	catalog, err := s.Store.Catalog(ctx)
	if err != nil {
		return err
	}
	if err := catalog.ValidateHosts(limits.Hosts); err != nil {
		return err
	}
	return catalog.ValidatePlugins(limits.Plugins)
}

func (s *server) getWorkspace(w http.ResponseWriter, r *http.Request) error {
	workspace, err := s.Store.Workspace(r.Context(), r.PathValue("workspace"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, workspace)
	return nil
}

func (s *server) deleteWorkspace(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("workspace")
	if name == config.DefaultWorkspace {
		return &apiError{http.StatusConflict, "protected", "The default workspace cannot be deleted."}
	}
	if err := s.Store.DeleteWorkspace(r.Context(), name); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) applyConfig(w http.ResponseWriter, r *http.Request) error {
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	catalog, err := s.Store.Catalog(r.Context())
	if err != nil {
		return err
	}
	declaration, err := catalog.ParseFile(content)
	if err != nil {
		return err
	}
	workspace := r.PathValue("workspace")
	if declaration.Workspace != workspace {
		return invalidField("workspace", "does not match the URL")
	}
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	dryRun := r.URL.Query().Get("dry_run") == "true"
	changes, err := s.Store.Apply(r.Context(), declaration, dryRun)
	if err != nil {
		return err
	}
	if changes == nil {
		changes = []config.Change{}
	}
	reply(w, http.StatusOK, map[string]any{"dry_run": dryRun, "changes": changes})
	return nil
}
