package adminapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/pki"
)

// joinTokenDuration is how long the token of a gateway works: the time to paste a command.
const joinTokenDuration = time.Hour

func (s *server) listJoinTokens(w http.ResponseWriter, r *http.Request) error {
	tokens, err := s.Store.JoinTokens(r.Context())
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"items": tokens})
	return nil
}

func (s *server) createJoinToken(w http.ResponseWriter, r *http.Request) error {
	wanted, err := s.readJoinToken(r)
	if err != nil {
		return err
	}
	value, err := s.NewJoinToken()
	if errors.Is(err, pki.ErrNoAuthority) || errors.Is(err, pki.ErrForeignAuthority) {
		return &apiError{http.StatusConflict, "no_authority", "The control plane cannot sign the certificate of a gateway: " + err.Error() + "."}
	}
	if err != nil {
		return err
	}
	token, err := s.Store.CreateJoinToken(r.Context(), apikey.Hash(value), wanted)
	if errors.Is(err, store.ErrNotFound) {
		return invalidField("cluster", "does not exist")
	}
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusCreated, struct {
		store.JoinToken
		Value string `json:"token"`
	}{token, value})
	return nil
}

func (s *server) readJoinToken(r *http.Request) (store.JoinToken, error) {
	var body struct {
		Name      string     `json:"name"`
		Cluster   string     `json:"cluster"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := decode(r, &body); err != nil {
		return store.JoinToken{}, err
	}
	if !config.ValidName(body.Name) {
		return store.JoinToken{}, invalidField("name", "is not a valid name")
	}
	if body.ExpiresAt == nil {
		if body.Cluster != "" {
			return store.JoinToken{}, invalidField("expires_at", "is required for a cluster")
		}
		body.ExpiresAt = new(s.Now().Add(joinTokenDuration))
	}
	if left := body.ExpiresAt.Sub(s.Now()); left <= 0 || left > maxTokenDuration {
		return store.JoinToken{}, invalidField("expires_at", "must be in the future, a year from now at most")
	}
	return store.JoinToken{Name: body.Name, Cluster: body.Cluster, ExpiresAt: *body.ExpiresAt}, nil
}

func (s *server) deleteJoinToken(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteJoinToken(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) removeDataPlane(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.RemoveDataPlane(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
