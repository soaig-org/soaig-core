package adminapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
)

// adminTokenName is the author of what is done with SOAIG_ADMIN_TOKEN.
const adminTokenName = "admin-token"

// caller is who sends a request.
type caller struct {
	store.Caller
	// tokenHash is empty for SOAIG_ADMIN_TOKEN, which belongs to nobody.
	tokenHash string
	// manages is the workspace of a controller, empty for everyone else.
	manages string
}

func (c caller) isUser() bool { return c.tokenHash != "" }

type callerKey struct{}

func callerOf(r *http.Request) caller { return callerIn(r.Context()) }

func callerIn(ctx context.Context) caller {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c
}

func forbidden(message string) *apiError {
	return &apiError{http.StatusForbidden, "forbidden", message}
}

// access tells whether a caller may use an operation. It returns the error to
// answer with, or nil.
type access func(caller, *http.Request) error

func signedIn(caller, *http.Request) error { return nil }

func user(c caller, _ *http.Request) error {
	if !c.isUser() {
		return forbidden("SOAIG_ADMIN_TOKEN is not a user: it has no password and no tokens.")
	}
	return nil
}

// localUser leaves out the people of the identity provider: their password is
// not here, and a token would outlive their departure.
func localUser(c caller, r *http.Request) error {
	if c.External {
		return forbidden("Your account belongs to the identity provider: it has no password and no tokens here.")
	}
	return user(c, r)
}

// localSession leaves out the scripts too: a token must not replace what protects its user.
func localSession(c caller, r *http.Request) error {
	if err := localUser(c, r); err != nil {
		return err
	}
	if !c.Session {
		return forbidden("Sign in to do this: a token is not enough.")
	}
	return nil
}

func administrator(c caller, _ *http.Request) error {
	if !c.Administrator {
		return forbidden("Only an administrator may do this.")
	}
	return nil
}

// viewer hides the workspaces that the caller cannot read.
func viewer(c caller, r *http.Request) error {
	workspace := r.PathValue("workspace")
	if c.In(workspace) == "" {
		return noWorkspace(workspace)
	}
	return nil
}

func editor(c caller, r *http.Request) error {
	if err := viewer(c, r); err != nil {
		return err
	}
	if c.In(r.PathValue("workspace")) != store.RoleEditor {
		return forbidden("You may read this workspace, not change it.")
	}
	return nil
}

// certifier may give certificates to a workspace.
func certifier(c caller, r *http.Request) error {
	if c.manages != "" && c.manages == r.PathValue("workspace") {
		return nil
	}
	return administrator(c, r)
}

// allow runs an operation when the caller has the right to use it.
func allow(check access, handle handlerFunc) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		if err := check(callerOf(r), r); err != nil {
			return err
		}
		return handle(w, r)
	}
}

// authenticate finds the caller, and limits the size of the requests.
func (s *server) authenticate(next http.Handler) http.Handler {
	return s.handler(func(w http.ResponseWriter, r *http.Request) error {
		c, err := s.identify(r)
		if errors.Is(err, store.ErrNotFound) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="soaig"`)
			return &apiError{http.StatusUnauthorized, "unauthorized", "A valid token is required."}
		}
		if err != nil {
			return err
		}
		if c.Scope == store.ScopeMonitoring && !isMonitoring(r) {
			return forbidden("This token only opens the monitoring.")
		}
		ctx := context.WithValue(r.Context(), callerKey{}, c)
		r = r.WithContext(store.WithAuthor(ctx, c.Name))
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
		return nil
	})
}

// isMonitoring tells whether a token that only opens the monitoring may do this.
func isMonitoring(r *http.Request) bool {
	switch r.URL.Path {
	case mcpPath:
		return true
	case "/v1/problems", "/metrics":
		return r.Method == http.MethodGet
	default:
		return false
	}
}

func (s *server) identify(r *http.Request) (caller, error) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return caller{}, store.ErrNotFound
	}
	sum := sha256.Sum256([]byte(token))
	if s.Token != "" && subtle.ConstantTimeCompare(sum[:], s.tokenHash[:]) == 1 {
		return caller{Caller: store.Caller{Name: adminTokenName, Rights: store.Rights{Administrator: true}}}, nil
	}
	hash := apikey.Hash(token)
	found, err := s.Store.Authenticate(r.Context(), hash)
	if errors.Is(err, store.ErrNotFound) && s.Pods != nil && looksSigned(token) {
		return s.identifyPod(r.Context(), token)
	}
	return caller{Caller: found, tokenHash: hash}, err
}
