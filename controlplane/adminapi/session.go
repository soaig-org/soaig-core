package adminapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/password"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	defaultSessionDuration = 12 * time.Hour
	maxTokenDuration       = 366 * 24 * time.Hour

	methodPassword  = "password"
	methodOIDC      = "oidc"
	methodAdminLink = "admin_link"
)

// checkPassword compares a password with the one of a user, a limited number of
// times. It returns the name of the user, empty when the password is wrong.
func (s *server) checkPassword(r *http.Request, login, given string) (string, error) {
	// Attempts are counted by login, before the user is known: an address that
	// shared the count of its user would tell whose it is.
	login = signInKey(login)
	if !s.attempts.start(login, s.Now()) {
		s.Signals.WrongPassword()
		s.noteFailure(r, methodPassword, "", "too_many_attempts")
		return "", &apiError{http.StatusTooManyRequests, "too_many_attempts", "Too many wrong passwords. Try again in a minute."}
	}
	found, err := s.Store.Credentials(r.Context(), login)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	if !password.Matches(r.Context(), found.PasswordHash, given) {
		s.Signals.WrongPassword()
		s.noteFailure(r, methodPassword, found.Name, "wrong_password")
		return "", nil
	}
	s.attempts.succeed(login)
	s.renewHash(r.Context(), found, given)
	return found.Name, nil
}

// renewHash replaces a hash of an earlier version, which only the password itself allows. A
// failure refuses nobody: the next sign in tries again.
func (s *server) renewHash(ctx context.Context, found store.Credentials, given string) {
	if !password.Former(found.PasswordHash) {
		return
	}
	if err := s.Store.RenewPasswordHash(ctx, found, password.Hash(given)); err != nil {
		s.Logger.ErrorContext(ctx, "the hash of a password was not renewed", "user", found.Name, "error", err)
	}
}

// signInKey gives every spelling of an address the same key. Names are exact.
func signInKey(login string) string {
	if strings.Contains(login, "@") {
		return strings.ToLower(login)
	}
	return login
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
	name, err := s.checkPassword(r, credentials.Name, credentials.Password)
	if err != nil {
		return err
	}
	if name == "" {
		return &apiError{http.StatusUnauthorized, "unauthorized", "The name or the password is wrong."}
	}
	return s.askSecondFactor(w, r, name, false)
}

// enter opens the session of somebody who proved who they are.
func (s *server) enter(w http.ResponseWriter, r *http.Request, method, user string) error {
	token, hash, expiresAt := s.newSession()
	if err := s.Store.OpenSession(r.Context(), user, hash, expiresAt); err != nil {
		return err
	}
	s.noteSignIn(r, method, user)
	replySession(w, token, expiresAt)
	return nil
}

// noteSignIn and noteFailure tell the log and the SIEM. The name of a user who failed is only
// the one of a user who exists: people type their password in the wrong field.
// The details are only for the log.
func (s *server) noteSignIn(r *http.Request, method, user string) {
	s.Logger.InfoContext(r.Context(), "sign in", "user", user, "method", method, "client", s.Addresses.client(r).String())
	s.SignIns.Succeeded(r.Context(), s.signIn(r, method, user))
}

func (s *server) noteFailure(r *http.Request, method, user, reason string, details ...any) {
	s.Logger.With(details...).WarnContext(r.Context(), "sign in refused", "user", user, "method", method,
		"client", s.Addresses.client(r).String(), "reason", reason)
	s.SignIns.Failed(s.signIn(r, method, user), reason)
}

func (s *server) signIn(r *http.Request, method, user string) store.SignIn {
	return store.SignIn{At: s.Now(), User: user, Method: method, Client: s.Addresses.client(r).String()}
}

func (s *server) newSession() (token, hash string, expiresAt time.Time) {
	token, hash = apikey.Generate()
	return token, hash, s.Now().Add(s.SessionDuration).UTC().Truncate(time.Second)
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
	s.forgetCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) getMe(w http.ResponseWriter, r *http.Request) error {
	c := callerOf(r)
	app, err := s.authenticatorOf(r.Context(), c)
	if err != nil {
		return err
	}
	document := struct {
		Name string `json:"name"`
		store.Profile
		store.Rights
		External      bool           `json:"external"`
		Authenticator *authenticator `json:"authenticator,omitempty"`
		ExpiresAt     *time.Time     `json:"expires_at,omitempty"`
		IdleMinutes   int            `json:"idle_minutes,omitempty"`
	}{Name: c.Name, Profile: c.Profile, Rights: c.Rights, External: c.External, Authenticator: app, IdleMinutes: int(s.IdleTimeout / time.Minute)}
	if document.Roles == nil {
		document.Roles = map[string]store.Role{}
	}
	if c.isUser() {
		document.ExpiresAt = &c.ExpiresAt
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
	c := callerOf(r)
	holder := owner{c.Administrator, []string{c.Name, c.FirstName, c.LastName, c.Email}}
	if err := holder.checkPassword("new", body.New); err != nil {
		return err
	}
	name, err := s.checkPassword(r, c.Name, body.Current)
	if err != nil {
		return err
	}
	if name == "" {
		return invalidField("current", "is not your password")
	}
	if err := s.Store.ChangePassword(r.Context(), name, password.Hash(body.New), c.tokenHash); err != nil {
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
