package adminapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/password"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	sessionDuration  = 12 * time.Hour
	maxTokenDuration = 366 * 24 * time.Hour
)

// checkPassword compares a password with the one of a user, a limited number of
// times.
func (s *server) checkPassword(r *http.Request, name, given string) (bool, error) {
	if !s.attempts.start(name, s.Now()) {
		s.Signals.WrongPassword()
		return false, &apiError{http.StatusTooManyRequests, "too_many_attempts", "Too many wrong passwords. Try again in a minute."}
	}
	hash, err := s.Store.PasswordHash(r.Context(), name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	if !password.Matches(r.Context(), hash, given) {
		s.Signals.WrongPassword()
		return false, nil
	}
	s.attempts.succeed(name)
	return true, nil
}

func (s *server) openSession(w http.ResponseWriter, r *http.Request) error {
	var credentials struct {
		Name     string `json:"name"`
		Password string `json:"password"`
		// Code and Verifier come from a sign in at the identity provider.
		Code     string `json:"code"`
		Verifier string `json:"verifier"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := decode(r, &credentials); err != nil {
		return err
	}
	if credentials.Code != "" {
		return s.redeemCode(w, r, credentials.Code, credentials.Verifier)
	}
	right, err := s.checkPassword(r, credentials.Name, credentials.Password)
	if err != nil {
		return err
	}
	if !right {
		return &apiError{http.StatusUnauthorized, "unauthorized", "The name or the password is wrong."}
	}
	token, hash, expiresAt := s.newSession()
	if err := s.Store.OpenSession(r.Context(), credentials.Name, hash, expiresAt); err != nil {
		return err
	}
	replySession(w, token, expiresAt)
	return nil
}

func (s *server) newSession() (token, hash string, expiresAt time.Time) {
	token, hash = apikey.Generate()
	return token, hash, s.Now().Add(sessionDuration).UTC().Truncate(time.Second)
}

func replySession(w http.ResponseWriter, token string, expiresAt time.Time) {
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusCreated, map[string]any{"token": token, "expires_at": expiresAt})
}

func (s *server) closeSession(w http.ResponseWriter, r *http.Request) error {
	if c := callerOf(r); c.Session {
		if err := s.Store.CloseSession(r.Context(), c.tokenHash); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) getMe(w http.ResponseWriter, r *http.Request) error {
	c := callerOf(r)
	document := map[string]any{"name": c.Name, "administrator": c.Administrator, "roles": c.Roles, "external": c.External}
	if c.Roles == nil {
		document["roles"] = map[string]store.Role{}
	}
	if c.isUser() {
		document["expires_at"] = c.ExpiresAt
	}
	reply(w, http.StatusOK, document)
	return nil
}

func (s *server) changePassword(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if err := checkNewPassword("new", body.New); err != nil {
		return err
	}
	c := callerOf(r)
	right, err := s.checkPassword(r, c.Name, body.Current)
	if err != nil {
		return err
	}
	if !right {
		return invalidField("current", "is not your password")
	}
	if err := s.Store.ChangePassword(r.Context(), c.Name, password.Hash(body.New), c.tokenHash); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) listTokens(w http.ResponseWriter, r *http.Request) error {
	tokens, err := s.Store.Tokens(r.Context(), callerOf(r).Name)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"items": tokens})
	return nil
}

func (s *server) createToken(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Name      string    `json:"name"`
		ExpiresAt time.Time `json:"expires_at"`
		Scope     string    `json:"scope"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !config.ValidName(body.Name) {
		return invalidField("name", "is not a valid name")
	}
	if left := body.ExpiresAt.Sub(s.Now()); left <= 0 || left > maxTokenDuration {
		return invalidField("expires_at", "must be in the future, a year from now at most")
	}
	if body.Scope != "" && body.Scope != store.ScopeMonitoring {
		return invalidField("scope", `must be "monitoring", or missing for all your rights`)
	}
	value, hash := apikey.Generate()
	token, err := s.Store.CreateToken(r.Context(), callerOf(r).Name, hash,
		store.Token{Name: body.Name, ExpiresAt: body.ExpiresAt, Scope: body.Scope})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusCreated, struct {
		store.Token
		Value string `json:"token"`
	}{token, value})
	return nil
}

func (s *server) deleteToken(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteToken(r.Context(), callerOf(r).Name, r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
