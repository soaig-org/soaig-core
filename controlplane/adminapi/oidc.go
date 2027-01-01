package adminapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/oidc"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
)

// How long the portal has to exchange the code that it receives for a session.
const codeDuration = time.Minute

// A SHA-256 in base64url.
var validChallenge = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// IdentityProvider signs people in outside Soaig.
type IdentityProvider interface {
	Begin(ctx context.Context, challenge string, now time.Time) (string, error)
	Finish(ctx context.Context, answer url.Values, now time.Time) (oidc.Person, string, error)
}

// SingleSignOn lets people sign in with an OpenID Connect provider.
type SingleSignOn struct {
	Provider IdentityProvider
	// Name is shown on the button of the portal.
	Name string
	// Portal is the address where people come back.
	Portal string
}

func (s *server) listMethods(w http.ResponseWriter, r *http.Request) error {
	type provider struct {
		Name string `json:"name"`
	}
	methods := struct {
		Password bool        `json:"password"`
		OIDC     *provider   `json:"oidc"`
		SignUp   *invitation `json:"sign_up"`
		// AdminToken is false when the control plane has none.
		AdminToken bool `json:"admin_token"`
		// FirstAdministrator is true while nobody has an account.
		FirstAdministrator bool `json:"first_administrator"`
		// HTTPSOnly is true when a browser of another machine must come in HTTPS.
		HTTPSOnly bool `json:"https_only"`
	}{Password: true, AdminToken: s.Token != "", HTTPSOnly: s.HTTPSOnly}
	if s.SingleSignOn != nil {
		methods.OIDC = &provider{s.SingleSignOn.Name}
	}
	var err error
	if methods.SignUp, err = s.invitation(r.Context()); err != nil {
		return err
	}
	hasUsers, err := s.Store.HasUsers(r.Context())
	if err != nil {
		return err
	}
	methods.FirstAdministrator = !hasUsers
	reply(w, http.StatusOK, methods)
	return nil
}

// beginSignIn sends the browser to the provider.
func (s *server) beginSignIn(w http.ResponseWriter, r *http.Request) error {
	if s.SingleSignOn == nil {
		return notFound("There is no identity provider.")
	}
	challenge := r.URL.Query().Get("challenge")
	if !validChallenge.MatchString(challenge) {
		return &apiError{http.StatusBadRequest, "bad_request", "challenge must be a SHA-256 in base64url."}
	}
	address, err := s.SingleSignOn.Provider.Begin(r.Context(), challenge, s.Now())
	if err != nil {
		s.refuseSignIn(w, r, err)
		return nil
	}
	redirect(w, address)
	return nil
}

// finishSignIn receives the browser that comes back from the provider. The portal
// gets a code in place of the session: an address stays in the history.
func (s *server) finishSignIn(w http.ResponseWriter, r *http.Request) error {
	if s.SingleSignOn == nil {
		return notFound("There is no identity provider.")
	}
	person, challenge, err := s.SingleSignOn.Provider.Finish(r.Context(), r.URL.Query(), s.Now())
	if err != nil {
		s.refuseSignIn(w, r, err)
		return nil
	}
	if person.Name == adminTokenName {
		s.refuseSignIn(w, r, store.ErrConflict)
		return nil
	}
	code, hash := apikey.Generate()
	fragment, err := s.recognize(r.Context(), person, store.SignInCode{Hash: hash, Challenge: challenge, ExpiresAt: s.Now().Add(codeDuration)})
	if err != nil {
		s.refuseSignIn(w, r, err)
		return nil
	}
	redirect(w, s.SingleSignOn.Portal+"#"+fragment+"="+code)
	return nil
}

// recognize lets a person in. One who has no right yet may create a workspace, when the
// sign-up is open to their address. It returns what the portal does with the code.
func (s *server) recognize(ctx context.Context, person oidc.Person, code store.SignInCode) (fragment string, err error) {
	user := store.ExternalUser{
		Subject: person.Subject, Name: person.Name, FirstName: person.FirstName, LastName: person.LastName, Email: person.Email, Groups: person.Groups,
	}
	refusal := s.Store.AcceptExternalUser(ctx, user, code)
	if !errors.Is(refusal, store.ErrNoRole) {
		return "code", refusal
	}
	signUp, err := s.Store.SignUp(ctx)
	if err != nil {
		return "", err
	}
	if !s.canSignUp() || person.EmailDenied || !signUp.Accepts(strings.ToLower(person.Email)) {
		return "", refusal
	}
	code.ExpiresAt = s.Now().Add(store.SignUpValidity)
	return "new-workspace", s.Store.RequestExternalSignUp(ctx, user, code)
}

// refuseSignIn brings the browser back to the portal with a reason that says
// nothing more to a stranger. The details are in the log.
func (s *server) refuseSignIn(w http.ResponseWriter, r *http.Request, err error) {
	reason := "provider_refused"
	switch {
	case errors.Is(err, oidc.ErrExpired):
		reason = "expired"
	case errors.Is(err, store.ErrNoRole):
		reason = "no_role"
	case errors.Is(err, store.ErrConflict):
		reason = "name_taken"
	}
	s.noteFailure(r, methodOIDC, "", reason, "error", err)
	redirect(w, s.SingleSignOn.Portal+"#error="+reason)
}

func redirect(w http.ResponseWriter, address string) {
	w.Header().Set("Location", address)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

// redeemCode opens the session of the person who holds a code, and the verifier
// whose hash is the challenge that began the sign in: a stolen code is useless.
func (s *server) redeemCode(w http.ResponseWriter, r *http.Request, code, verifier string) error {
	token, hash, expiresAt := s.newSession()
	name, err := s.Store.RedeemCode(r.Context(), apikey.Hash(code), challengeOf(verifier), hash, expiresAt)
	if errors.Is(err, store.ErrNotFound) {
		s.noteFailure(r, methodOIDC, "", "wrong_code")
		return wrongCode()
	}
	if err != nil {
		return err
	}
	s.noteSignIn(r, methodOIDC, name)
	replySession(w, token, expiresAt)
	return nil
}

func wrongCode() error {
	return &apiError{http.StatusUnauthorized, "unauthorized", "The code is wrong, was used, or has expired."}
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
