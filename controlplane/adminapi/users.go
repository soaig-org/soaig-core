package adminapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/soaig-org/soaig-core/controlplane/password"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	minPasswordLength = 12
	maxPasswordLength = 128
)

func checkNewPassword(field, value string) error {
	if length := len([]rune(value)); length < minPasswordLength || length > maxPasswordLength {
		return invalidField(field, fmt.Sprintf("must have between %d and %d characters", minPasswordLength, maxPasswordLength))
	}
	return nil
}

// checkRoles refuses unknown roles and workspaces: a role in a workspace that
// does not exist would apply to whoever creates it later.
func (s *server) checkRoles(ctx context.Context, roles map[string]store.Role) error {
	for workspace, role := range roles {
		field := "roles." + workspace
		if role != store.RoleEditor && role != store.RoleViewer {
			return invalidField(field, "must be editor or viewer")
		}
		if workspace == store.EveryWorkspace {
			continue
		}
		_, err := s.Store.Workspace(ctx, workspace)
		if errors.Is(err, store.ErrNotFound) {
			return invalidField(field, "is not the name of a workspace")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *server) listUsers(w http.ResponseWriter, r *http.Request) error {
	limit, err := pageSize(r)
	if err != nil {
		return err
	}
	// One more than asked tells whether another page follows.
	users, err := s.Store.Users(r.Context(), r.URL.Query().Get("after"), limit+1)
	if err != nil {
		return err
	}
	page := map[string]any{}
	if len(users) > limit {
		users = users[:limit]
		page["next"] = users[limit-1].Name
	}
	page["items"] = users
	reply(w, http.StatusOK, page)
	return nil
}

func (s *server) getUser(w http.ResponseWriter, r *http.Request) error {
	found, err := s.Store.User(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, found)
	return nil
}

func (s *server) createUser(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Name     string `json:"name"`
		Password string `json:"password"`
		store.Rights
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !config.ValidName(body.Name) || body.Name == adminTokenName {
		return invalidField("name", "is not a valid name")
	}
	if err := checkNewPassword("password", body.Password); err != nil {
		return err
	}
	if err := s.checkRoles(r.Context(), body.Roles); err != nil {
		return err
	}
	created, err := s.Store.CreateUser(r.Context(), body.Name, body.Rights, password.Hash(body.Password))
	if err != nil {
		return err
	}
	reply(w, http.StatusCreated, created)
	return nil
}

func (s *server) updateUser(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Password      *string               `json:"password"`
		Administrator *bool                 `json:"administrator"`
		Roles         map[string]store.Role `json:"roles"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	// A missing right must not be read as a right to remove.
	if body.Administrator == nil {
		return invalidField("administrator", "is required")
	}
	if body.Roles == nil {
		return invalidField("roles", "is required")
	}
	if err := s.checkRoles(r.Context(), body.Roles); err != nil {
		return err
	}
	var hash string
	if body.Password != nil {
		if err := checkNewPassword("password", *body.Password); err != nil {
			return err
		}
		hash = password.Hash(*body.Password)
	}
	rights := store.Rights{Administrator: *body.Administrator, Roles: body.Roles}
	updated, err := s.Store.UpdateUser(r.Context(), r.PathValue("name"), rights, hash)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, updated)
	return nil
}

func (s *server) deleteUser(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteUser(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
