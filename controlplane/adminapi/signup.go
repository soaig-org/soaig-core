package adminapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/password"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
)

const maxLabelLength = 63

// validLabel accepts what can begin a host: the workspace of a new user has the one of its name.
var validLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// invitation is what a stranger needs to know to sign up.
type invitation struct {
	EmailDomains []string `json:"email_domains"`
	HostDomain   string   `json:"host_domain"`
	// Emails is false when only the identity provider can tell who owns an address.
	Emails bool `json:"emails"`
}

// invitation returns nil when nobody may sign up.
func (s *server) invitation(ctx context.Context) (*invitation, error) {
	signUp, err := s.Store.SignUp(ctx)
	if err != nil || !signUp.Enabled || !s.canSignUp() {
		return nil, err
	}
	return &invitation{signUp.EmailDomains, signUp.HostDomain, s.Emails}, nil
}

// canSignUp tells whether people can prove who they are: with a link in an email, or at the identity provider.
func (s *server) canSignUp() bool {
	return s.PortalAddress != "" && (s.Emails || s.SingleSignOn != nil)
}

func (s *server) getSignUp(w http.ResponseWriter, r *http.Request) error {
	signUp, err := s.Store.SignUp(r.Context())
	if err != nil {
		return err
	}
	s.replySignUp(w, signUp)
	return nil
}

func (s *server) replySignUp(w http.ResponseWriter, signUp store.SignUp) {
	reply(w, http.StatusOK, struct {
		// Available is false when nobody can prove who they are.
		Available bool `json:"available"`
		store.SignUp
	}{s.canSignUp(), signUp})
}

func (s *server) putSignUp(w http.ResponseWriter, r *http.Request) error {
	var body store.SignUp
	if err := decode(r, &body); err != nil {
		return err
	}
	if err := s.checkSignUp(r.Context(), &body); err != nil {
		return err
	}
	err := s.Store.PutSignUp(r.Context(), body)
	if errors.Is(err, store.ErrNotFound) {
		return invalidField("cluster", "is not the name of a cluster")
	}
	if err != nil {
		return err
	}
	s.replySignUp(w, body)
	return nil
}

// checkSignUp cleans the settings, then refuses the wrong ones.
func (s *server) checkSignUp(ctx context.Context, signUp *store.SignUp) error {
	domains := []string{}
	for i, domain := range signUp.EmailDomains {
		domain = strings.ToLower(strings.TrimSpace(domain))
		if strings.Contains(domain, "@") || !validEmail("someone@"+domain) {
			return invalidField(fmt.Sprintf("email_domains[%d]", i), "must be the domain of email addresses, such as example.com")
		}
		domains = append(domains, domain)
	}
	slices.Sort(domains)
	signUp.EmailDomains = slices.Compact(domains)
	signUp.HostDomain = strings.ToLower(strings.TrimSpace(signUp.HostDomain))
	catalog, err := s.Store.Catalog(ctx)
	if err != nil {
		return err
	}
	// The longest name must fit too.
	longest := signUp.Host(strings.Repeat("a", maxLabelLength))
	if signUp.HostDomain != "" && catalog.ValidateHosts([]string{longest}) != nil {
		return invalidField("host_domain", "must be a domain, such as apis.example.com")
	}
	if err := catalog.ValidatePlugins(signUp.Plugins); err != nil {
		return err
	}
	return s.checkOpening(signUp)
}

// checkOpening refuses a sign-up that could not work.
func (s *server) checkOpening(signUp *store.SignUp) error {
	switch {
	case !signUp.Enabled:
		return nil
	case !s.canSignUp():
		return invalidField("enabled", "needs the portal, SOAIG_PUBLIC_URL, and SOAIG_SMTP_SERVER or SOAIG_OIDC_ISSUER on the control plane")
	case len(signUp.EmailDomains) == 0:
		return invalidField("email_domains", "is required to open the sign-up")
	case signUp.HostDomain == "":
		return invalidField("host_domain", "is required to open the sign-up")
	default:
		return nil
	}
}

// openSignUp returns the settings, or an error when nobody may sign up.
func (s *server) openSignUp(ctx context.Context) (store.SignUp, error) {
	signUp, err := s.Store.SignUp(ctx)
	if err == nil && (!signUp.Enabled || !s.canSignUp()) {
		err = notFound("Nobody may sign up here. Ask an administrator for an account.")
	}
	return signUp, err
}

// requestSignUp sends a link to an address. The answer never says whether it has an account.
func (s *server) requestSignUp(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Email string `json:"email"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := decode(r, &body); err != nil {
		return err
	}
	signUp, err := s.openSignUp(r.Context())
	if err != nil {
		return err
	}
	if !s.Emails {
		return notFound("No email can leave. Sign up with the identity provider.")
	}
	address := strings.ToLower(strings.TrimSpace(body.Email))
	if !validEmail(address) {
		return invalidField("email", "is not an email address")
	}
	if !signUp.Accepts(address) {
		return invalidField("email", "must be in one of these domains: "+strings.Join(signUp.EmailDomains, ", "))
	}
	code, hash := apikey.Generate()
	if err := s.Store.RequestSignUp(r.Context(), hash, linkEmail(address, s.PortalAddress, code), knownEmail(address, s.PortalAddress)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

const signUpFooter = "\nIf you did not ask for it, ignore this email: nothing happens.\n"

// linkEmail holds the code after a "#", which no server receives.
func linkEmail(address, portal, code string) store.Email {
	return store.Email{
		Recipient: address,
		Subject:   "[Soaig] Create your account",
		Body: fmt.Sprintf("Open this link to choose your name and your password:\n%s#sign-up=%s\n\nIt works once, for %.0f minutes.\n%s",
			portal, code, store.SignUpValidity.Minutes(), signUpFooter),
	}
}

func knownEmail(address, portal string) store.Email {
	return store.Email{
		Recipient: address,
		Subject:   "[Soaig] You already have an account",
		Body: fmt.Sprintf("Somebody asked for an account with this address, which already has one. Sign in with it:\n%s\n\nIf you lost your password, ask an administrator for a new one.\n%s",
			portal, signUpFooter),
	}
}

// newAccount is what a person sends to create their account and their workspace.
type newAccount struct {
	Code string `json:"code"`
	// Verifier proves that the code comes from the identity provider, which knows the
	// person: only the name counts then.
	Verifier  string `json:"verifier"`
	Name      string `json:"name"`
	Password  string `json:"password"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

// acceptSignUp creates the account and the workspace of the person who holds a code, then
// opens their session.
func (s *server) acceptSignUp(w http.ResponseWriter, r *http.Request) error {
	var body newAccount
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := decode(r, &body); err != nil {
		return err
	}
	if _, err := s.openSignUp(r.Context()); err != nil {
		return err
	}
	method, create := methodPassword, s.createLocalAccount
	if body.Verifier != "" {
		method, create = methodOIDC, s.createExternalAccount
	}
	user, err := create(r.Context(), body)
	if err != nil {
		return signUpProblem(err)
	}
	if method == methodOIDC {
		return s.enter(w, r, method, user)
	}
	return s.askSecondFactor(w, r, user, true)
}

func (s *server) createExternalAccount(ctx context.Context, account newAccount) (user string, err error) {
	if err := checkLabel(account.Name); err != nil {
		return "", err
	}
	user, err = s.Store.AcceptExternalSignUp(ctx, apikey.Hash(account.Code), challengeOf(account.Verifier), account.Name)
	if errors.Is(err, store.ErrNotFound) {
		return "", wrongCode()
	}
	return user, err
}

func (s *server) createLocalAccount(ctx context.Context, account newAccount) (user string, err error) {
	// Before the hash of the password, which is slow: a stranger must not ask for it.
	hash := apikey.Hash(account.Code)
	if requested, err := s.Store.SignUpRequested(ctx, hash); err != nil || !requested {
		return "", wrongLink(err)
	}
	if err := checkLabel(account.Name); err != nil {
		return "", err
	}
	if err := checkProfile(store.ProfileUpdate{FirstName: &account.FirstName, LastName: &account.LastName}); err != nil {
		return "", err
	}
	holder := owner{names: []string{account.Name, account.FirstName, account.LastName}}
	if err := holder.checkPassword("password", account.Password); err != nil {
		return "", err
	}
	profile := store.Profile{FirstName: account.FirstName, LastName: account.LastName}
	return account.Name, s.Store.AcceptSignUp(ctx, hash, account.Name, profile, password.Hash(account.Password))
}

func checkLabel(name string) error {
	if !validLabel.MatchString(name) || name == adminTokenName || name == adminLinkName {
		return invalidField("name", "must have lowercase letters, digits and hyphens only, 63 at most")
	}
	return nil
}

func signUpProblem(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return wrongLink(nil)
	case errors.Is(err, store.ErrConflict):
		return invalidField("name", "is taken")
	case errors.Is(err, store.ErrEmailTaken):
		return &apiError{http.StatusConflict, "already_exists", "This address already has an account. Sign in with it."}
	default:
		return err
	}
}

// wrongLink is the answer to a code that opens nothing, unless something else failed.
func wrongLink(err error) error {
	if err != nil {
		return err
	}
	return &apiError{http.StatusUnauthorized, "unauthorized", "The link is wrong, was used, or has expired. Ask for another one."}
}
