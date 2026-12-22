package adminapi

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

const maxGroupNameLength = 256

func (s *server) listGroups(w http.ResponseWriter, r *http.Request) error {
	groups, err := s.Store.Groups(r.Context())
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"items": groups})
	return nil
}

func (s *server) getGroup(w http.ResponseWriter, r *http.Request) error {
	found, err := s.Store.Group(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, found)
	return nil
}

func (s *server) putGroup(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	var body struct {
		Name string `json:"name"`
		rightsDocument
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !validGroupName(name) || body.Name != "" && body.Name != name {
		return invalidField("name", "must be the one of the address, a text of 256 bytes at most")
	}
	rights, err := s.checkRights(r.Context(), body.rightsDocument)
	if err != nil {
		return err
	}
	saved, err := s.Store.PutGroup(r.Context(), name, rights)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, saved)
	return nil
}

// validGroupName accepts what a provider may call a group, and PostgreSQL can hold.
func validGroupName(name string) bool {
	return len(name) <= maxGroupNameLength && utf8.ValidString(name) && !strings.ContainsRune(name, 0)
}

func (s *server) deleteGroup(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteGroup(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// rightsDocument replaces the rights of a user or of a group. A missing right
// must not be read as a right to remove.
type rightsDocument struct {
	Administrator *bool                 `json:"administrator"`
	Roles         map[string]store.Role `json:"roles"`
}

func (s *server) checkRights(ctx context.Context, d rightsDocument) (store.Rights, error) {
	if d.Administrator == nil {
		return store.Rights{}, invalidField("administrator", "is required")
	}
	if d.Roles == nil {
		return store.Rights{}, invalidField("roles", "is required")
	}
	return store.Rights{Administrator: *d.Administrator, Roles: d.Roles}, s.checkRoles(ctx, d.Roles)
}
