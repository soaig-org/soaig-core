package adminapi

import (
	"errors"
	"net/http"

	"github.com/soaig-org/soaig-core/controlplane/password"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
)

// adminLinkName is the author of what is done with the link of the command admin-link.
const adminLinkName = "admin-link"

const adminLinkPath = "/v1/session/admin-link"

// adminLinkUse is what the holder of a link sends.
type adminLinkUse struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

// useAdminLink creates the administrator who holds the link of the command admin-link, or
// gives them a new password, then opens their session.
func (s *server) useAdminLink(w http.ResponseWriter, r *http.Request) error {
	var body adminLinkUse
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := decode(r, &body); err != nil {
		return err
	}
	// Before the hash of the password, which is slow: a stranger must not ask for it.
	hash := apikey.Hash(body.Code)
	works, err := s.Store.AdminLinkWorks(r.Context(), hash)
	if err != nil {
		return err
	}
	if !works {
		return s.refuseAdminLink(r)
	}
	if !config.ValidName(body.Name) || body.Name == adminTokenName || body.Name == adminLinkName {
		return invalidField("name", "is not a valid name")
	}
	if err := (owner{true, []string{body.Name}}).checkPassword("password", body.Password); err != nil {
		return err
	}
	err = s.Store.UseAdminLink(store.WithAuthor(r.Context(), adminLinkName), hash, body.Name, password.Hash(body.Password))
	if errors.Is(err, store.ErrNotFound) {
		return s.refuseAdminLink(r)
	}
	if err != nil {
		return err
	}
	// Whoever runs the command holds the machine: a second factor would protect nothing.
	return s.enter(w, r, methodAdminLink, body.Name)
}

// revokeSentLink stops the link of a request that is refused because others could read it.
func (s *server) revokeSentLink(w http.ResponseWriter, r *http.Request) {
	var body adminLinkUse
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if decode(r, &body) != nil {
		return
	}
	if err := s.Store.RevokeAdminLink(r.Context(), apikey.Hash(body.Code)); err != nil {
		s.Logger.ErrorContext(r.Context(), "a link sent in HTTP still works: run admin-link again to replace it", "error", err)
	}
}

// refuseAdminLink answers a code that opens nothing.
func (s *server) refuseAdminLink(r *http.Request) error {
	s.noteFailure(r, methodAdminLink, "", "wrong_link")
	return &apiError{http.StatusUnauthorized, "unauthorized", "The link is wrong, was used, or has expired. Run soaig-control-plane admin-link again."}
}
