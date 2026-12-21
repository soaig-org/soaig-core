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
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(content, &body); err != nil || !config.ValidName(body.Name) {
		return invalidField("name", "is not a valid name")
	}
	workspace, err := s.Store.CreateWorkspace(r.Context(), body.Name)
	if err != nil {
		return err
	}
	reply(w, http.StatusCreated, workspace)
	return nil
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
	declaration, err := s.Catalog.ParseFile(content)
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
