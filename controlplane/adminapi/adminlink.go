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

// useAdminLink creates the administrator who holds the link of the command admin-link, or
// gives them a new password, then opens their session.
func (s *server) useAdminLink(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Code     string `json:"code"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := decode(r, &body); err != nil {
		return err
	}
	// Before the hash of the password, which is slow: a stranger must not ask for it.
	hash := apikey.Hash(body.Code)
	if works, err := s.Store.AdminLinkWorks(r.Context(), hash); err != nil || !works {
		return wrongAdminLink(err)
	}
	if !config.ValidName(body.Name) || body.Name == adminTokenName || body.Name == adminLinkName {
		return invalidField("name", "is not a valid name")
	}
	if err := checkNewPassword("password", body.Password); err != nil {
		return err
	}
	err := s.Store.UseAdminLink(store.WithAuthor(r.Context(), adminLinkName), hash, body.Name, password.Hash(body.Password))
	if errors.Is(err, store.ErrNotFound) {
		return wrongAdminLink(nil)
	}
	if err != nil {
		return err
	}
	token, session, expiresAt := s.newSession()
	if err := s.Store.OpenSession(r.Context(), body.Name, session, expiresAt); err != nil {
		return err
	}
	replySession(w, token, expiresAt)
	return nil
}

// wrongAdminLink is the answer to a code that opens nothing, unless something else failed.
func wrongAdminLink(err error) error {
	if err != nil {
		return err
	}
	return &apiError{http.StatusUnauthorized, "unauthorized", "The link is wrong, was used, or has expired. Run soaig-control-plane admin-link again."}
}
