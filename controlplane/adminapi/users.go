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
	// An administrator opens every workspace.
	minAdministratorPasswordLength = 15
	maxPasswordLength              = 128
)

// owner is who will use a password.
type owner struct {
	administrator bool
	names         []string
}

func (o owner) checkPassword(field, value string) error {
	shortest := minPasswordLength
	if o.administrator {
		shortest = minAdministratorPasswordLength
	}
	if length := len([]rune(value)); length < shortest || length > maxPasswordLength {
		return invalidField(field, fmt.Sprintf("must have between %d and %d characters", shortest, maxPasswordLength))
	}
	if password.Guessable(value, o.names...) {
		return invalidField(field, "is too easy to guess")
	}
	return nil
}

// checkRoles refuses unknown roles and workspaces: a role in a workspace that
// does not exist would apply to whoever creates it later.
func (s *server) checkRoles(ctx context.Context, roles map[string]store.Role) error {
	for workspace, role := range roles {
		field := "roles." + workspace
		if workspace == store.EveryWorkspace {
			if role != store.RoleEditor && role != store.RoleViewer {
				return invalidField(field, "must be editor or viewer")
			}
			continue
		}
		if role != store.RoleEditor && role != store.RoleViewer && role != store.RoleNone {
			return invalidField(field, "must be editor, viewer or none")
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
		store.Profile
		store.Rights
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !config.ValidName(body.Name) || body.Name == adminTokenName || body.Name == adminLinkName {
		return invalidField("name", "is not a valid name")
	}
	profile := store.ProfileUpdate{FirstName: &body.FirstName, LastName: &body.LastName, Email: &body.Email}
	if err := checkProfile(profile); err != nil {
		return err
	}
	holder := owner{body.Administrator, []string{body.Name, body.FirstName, body.LastName, body.Email}}
	if err := holder.checkPassword("password", body.Password); err != nil {
		return err
	}
	if err := s.checkRoles(r.Context(), body.Roles); err != nil {
		return err
	}
	created, err := s.Store.CreateUser(r.Context(), body.Name, body.Profile, body.Rights, password.Hash(body.Password))
	if err != nil {
		return emailProblem(err)
	}
	reply(w, http.StatusCreated, created)
	return nil
}

func (s *server) updateUser(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Password *string `json:"password"`
		store.ProfileUpdate
		rightsDocument
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	rights, err := s.checkRights(r.Context(), body.rightsDocument)
	if err != nil {
		return err
	}
	if err := checkProfile(body.ProfileUpdate); err != nil {
		return err
	}
	var hash string
	if body.Password != nil {
		holder, err := s.holderAfter(r, body.ProfileUpdate, rights)
		if err != nil {
			return err
		}
		if err := holder.checkPassword("password", *body.Password); err != nil {
			return err
		}
		hash = password.Hash(*body.Password)
	}
	updated, err := s.Store.UpdateUser(r.Context(), r.PathValue("name"), body.ProfileUpdate, rights, hash)
	if err != nil {
		return emailProblem(err)
	}
	reply(w, http.StatusOK, updated)
	return nil
}

// holderAfter is the owner of a password that changes together with their profile.
func (s *server) holderAfter(r *http.Request, changes store.ProfileUpdate, rights store.Rights) (owner, error) {
	user, err := s.Store.User(r.Context(), r.PathValue("name"))
	if err != nil {
		return owner{}, err
	}
	names := []string{user.Name, user.FirstName, user.LastName, user.Email}
	for _, changed := range []*string{changes.FirstName, changes.LastName, changes.Email} {
		if changed != nil {
			names = append(names, *changed)
		}
	}
	return owner{rights.Administrator, names}, nil
}

func (s *server) deleteUser(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteUser(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
