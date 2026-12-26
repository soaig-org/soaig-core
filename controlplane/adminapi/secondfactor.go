package adminapi

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/controlplane/totp"
	"github.com/soaig-org/soaig-core/internal/apikey"
)

const (
	// challengeDuration leaves the time to receive an email, or to install an application.
	challengeDuration = 10 * time.Minute
	issuer            = "Soaig"
)

// setup is what an authenticator application needs.
type setup struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
}

// challenge asks for a second factor. It opens nothing by itself.
type challenge struct {
	Challenge string       `json:"challenge"`
	Method    store.Factor `json:"method"`
	// SentTo is a part of the address that received the code.
	SentTo string `json:"sent_to,omitempty"`
	// Setup is nil when the user already has an application.
	Setup     *setup    `json:"setup,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// availableFactors are the ones that this control plane can check.
func (s *server) availableFactors() []store.Factor {
	available := []store.Factor{}
	if s.Store.KeepsCertificates() {
		available = append(available, store.FactorApp)
	}
	if s.Emails {
		available = append(available, store.FactorEmail)
	}
	return available
}

func (s *server) getSecondFactor(w http.ResponseWriter, r *http.Request) error {
	found, err := s.Store.SecondFactor(r.Context())
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, struct {
		store.SecondFactor
		Available []store.Factor `json:"available"`
	}{found, s.availableFactors()})
	return nil
}

func (s *server) putSecondFactor(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Methods []store.Factor `json:"methods"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if body.Methods == nil {
		return invalidField("methods", "is required")
	}
	for i, method := range body.Methods {
		if err := s.checkFactor(fmt.Sprintf("methods[%d]", i), method); err != nil {
			return err
		}
	}
	slices.Sort(body.Methods)
	methods, c := slices.Compact(body.Methods), callerOf(r)
	if c.isUser() && !c.External && c.Email == "" && slices.Equal(methods, []store.Factor{store.FactorEmail}) {
		return invalidField("methods", "would lock you out: your account has no email address")
	}
	if err := s.Store.PutSecondFactor(r.Context(), methods, c.tokenHash); err != nil {
		return err
	}
	return s.getSecondFactor(w, r)
}

func (s *server) checkFactor(field string, method store.Factor) error {
	switch {
	case slices.Contains(s.availableFactors(), method):
		return nil
	case method == store.FactorApp:
		return invalidField(field, "needs the file encryption.key on the control plane: run soaigctl certs again, and restart it")
	case method == store.FactorEmail:
		return invalidField(field, "needs SOAIG_SMTP_SERVER on the control plane")
	default:
		return invalidField(field, `must be "app" or "email"`)
	}
}

// askSecondFactor lets in a user whose password is right, or asks for the second factor that the
// administrator requires. ownsAddress is true when they have just opened a link sent to
// their address: another email would prove nothing more.
func (s *server) askSecondFactor(w http.ResponseWriter, r *http.Request, user string, ownsAddress bool) error {
	factors, err := s.Store.UserFactors(r.Context(), user)
	if err != nil {
		return err
	}
	method, isNew, err := s.chooseFactor(factors)
	if err != nil {
		s.noteFailure(r, methodPassword, user, "no_second_factor")
		return err
	}
	if method == "" || method == store.FactorEmail && ownsAddress {
		return s.enter(w, r, methodPassword, user)
	}
	var asked challenge
	if method == store.FactorEmail {
		asked, err = s.askByEmail(r.Context(), user, factors.Email)
	} else {
		asked, err = s.askApp(r.Context(), user, isNew)
	}
	if errors.Is(err, store.ErrTooManyEmails) {
		s.noteFailure(r, methodPassword, user, "too_many_emails")
	}
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusAccepted, asked)
	return nil
}

// chooseFactor returns the strongest factor of a user, empty when the password is enough.
// A password alone never adds an application when an email can tell who the user is.
func (s *server) chooseFactor(f store.UserFactors) (method store.Factor, isNew bool, err error) {
	accepts := func(method store.Factor) bool {
		return slices.Contains(f.Accepted, method) && slices.Contains(s.availableFactors(), method)
	}
	switch {
	case len(f.Accepted) == 0:
		return "", false, nil
	case accepts(store.FactorApp) && f.HasApp:
		return store.FactorApp, false, nil
	case accepts(store.FactorEmail) && f.Email != "":
		return store.FactorEmail, false, nil
	case accepts(store.FactorApp):
		return store.FactorApp, true, nil
	default:
		return "", false, noFactor()
	}
}

func noFactor() error {
	return forbidden("A second factor is required, and your account has none that works. Ask an administrator.")
}

func (s *server) askByEmail(ctx context.Context, user, address string) (challenge, error) {
	token, hash := apikey.Generate()
	number, _ := rand.Int(rand.Reader, big.NewInt(1_000_000)) // never fails
	code := fmt.Sprintf("%06d", number)
	asked := challenge{Challenge: token, Method: store.FactorEmail, SentTo: partOf(address), ExpiresAt: s.challengeEnd()}
	return asked, s.Store.OpenChallenge(ctx, store.Challenge{
		Hash: hash, User: user, ExpiresAt: asked.ExpiresAt, Email: codeEmail(address, code), EmailProof: emailProof(token, code),
	})
}

// askApp also gives what a new application needs.
func (s *server) askApp(ctx context.Context, user string, isNew bool) (challenge, error) {
	token, hash := apikey.Generate()
	asked := challenge{Challenge: token, Method: store.FactorApp, ExpiresAt: s.challengeEnd()}
	kept := store.Challenge{Hash: hash, User: user, ExpiresAt: asked.ExpiresAt}
	if isNew {
		kept.Secret = totp.NewSecret()
		asked.Setup = &setup{totp.Text(kept.Secret), totp.URI(kept.Secret, issuer, s.accountOf(user))}
	}
	return asked, s.Store.OpenChallenge(ctx, kept)
}

func (s *server) challengeEnd() time.Time {
	return s.Now().Add(challengeDuration).UTC().Truncate(time.Second)
}

// accountOf tells apart the accounts of several control planes in one application.
func (s *server) accountOf(user string) string {
	if address, err := url.Parse(s.PortalAddress); err == nil && address.Host != "" {
		return user + "@" + address.Host
	}
	return user
}

// partOf lets people recognize their address, and tells little to those who only have a password.
func partOf(address string) string {
	at := strings.LastIndex(address, "@")
	_, first := utf8.DecodeRuneInString(address)
	return address[:first] + "…" + address[at:]
}

// emailProof ties a code to its challenge, which the database does not hold: six digits
// alone would be easy to find from their hash.
func emailProof(token, code string) string {
	return apikey.Hash(token + " " + strings.TrimSpace(code))
}

func codeEmail(address, code string) *store.Email {
	return &store.Email{
		Recipient: address,
		Subject:   "[Soaig] Your sign-in code",
		Body: fmt.Sprintf("Your code is %s\n\nIt works once, for %.0f minutes.\n\nIf you are not signing in, someone knows your password: change it now.\n",
			code, challengeDuration.Minutes()),
	}
}

// answer is what a person gives to a challenge.
type answer struct {
	Challenge string `json:"challenge"`
	Code      string `json:"code"`
}

func (s *server) readAnswer(w http.ResponseWriter, r *http.Request) (store.Answer, error) {
	var body answer
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	err := decode(r, &body)
	return store.Answer{
		Hash: apikey.Hash(body.Challenge), Code: body.Code, Proof: emailProof(body.Challenge, body.Code), Now: s.Now(),
	}, err
}

// answerChallenge opens the session of the person who gives the right code.
func (s *server) answerChallenge(w http.ResponseWriter, r *http.Request) error {
	given, err := s.readAnswer(w, r)
	if err != nil {
		return err
	}
	token, hash, expiresAt := s.newSession()
	answered, err := s.Store.AnswerChallenge(r.Context(), given, store.Session{Hash: hash, ExpiresAt: expiresAt})
	if err != nil {
		s.noteWrongCode(r, answered.User, err)
		return s.codeProblem(err)
	}
	s.noteSignIn(r, methodPassword, answered.User)
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusCreated, struct {
		Token         string    `json:"token"`
		ExpiresAt     time.Time `json:"expires_at"`
		RecoveryCodes []string  `json:"recovery_codes,omitempty"`
	}{token, expiresAt, answered.RecoveryCodes})
	return nil
}

// noteWrongCode tells the SIEM that somebody who has the password stopped at the second factor.
func (s *server) noteWrongCode(r *http.Request, user string, err error) {
	switch {
	case errors.Is(err, store.ErrWrongCode):
		s.noteFailure(r, methodPassword, user, "wrong_code")
	case errors.Is(err, store.ErrTooManyCodes):
		s.noteFailure(r, methodPassword, user, "too_many_codes")
	}
}

func (s *server) codeProblem(err error) error {
	switch {
	case errors.Is(err, store.ErrWrongCode):
		s.Signals.WrongPassword()
		return invalidField("code", "is wrong, or was already used")
	case errors.Is(err, store.ErrNotFound):
		return &apiError{http.StatusUnauthorized, "unauthorized", "This sign in has expired. Start again."}
	case errors.Is(err, store.ErrNoEncryptionKey):
		return noFactor()
	default:
		return err
	}
}

// beginAuthenticator prepares another application for a person who is signed in. It asks for
// the password: an open session is not enough to replace what protects the account.
func (s *server) beginAuthenticator(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Password string `json:"password"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	c := callerOf(r)
	factors, err := s.Store.UserFactors(r.Context(), c.Name)
	if err != nil {
		return err
	}
	if !s.usesApp(factors) {
		return &apiError{http.StatusConflict, "not_accepted", "The administrator does not accept the authenticator applications."}
	}
	name, err := s.checkPassword(r, c.Name, body.Password)
	if err != nil {
		return err
	}
	if name == "" {
		return invalidField("password", "is not your password")
	}
	asked, err := s.askApp(r.Context(), name, true)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusCreated, asked)
	return nil
}

// finishAuthenticator replaces the application once the new one gives a right code.
func (s *server) finishAuthenticator(w http.ResponseWriter, r *http.Request) error {
	given, err := s.readAnswer(w, r)
	if err != nil {
		return err
	}
	recovery, err := s.Store.ReplaceAuthenticator(r.Context(), callerOf(r).Name, given)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("This code is too late. Start again.")
	}
	if err != nil {
		return s.codeProblem(err)
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusOK, map[string]any{"recovery_codes": recovery})
	return nil
}

func (s *server) resetAuthenticator(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.ResetAuthenticator(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// authenticator is what a person reads about their own application.
type authenticator struct {
	Active        bool `json:"active"`
	RecoveryCodes int  `json:"recovery_codes"`
}

func (s *server) usesApp(f store.UserFactors) bool {
	return slices.Contains(f.Accepted, store.FactorApp) && s.Store.KeepsCertificates()
}

// authenticatorOf returns nil when the person cannot use an application.
func (s *server) authenticatorOf(ctx context.Context, c caller) (*authenticator, error) {
	if !c.isUser() || c.External {
		return nil, nil
	}
	factors, err := s.Store.UserFactors(ctx, c.Name)
	if err != nil || !s.usesApp(factors) {
		return nil, err
	}
	return &authenticator{factors.HasApp, factors.RecoveryCodes}, nil
}
