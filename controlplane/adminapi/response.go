package adminapi

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// apiError is an error with its HTTP answer.
type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.message }

func notFound(message string) *apiError {
	return &apiError{http.StatusNotFound, "not_found", message}
}

// handlerFunc answers a request, or returns the error to answer with.
type handlerFunc func(http.ResponseWriter, *http.Request) error

// handler gives every operation the same error handling.
func (s *server) handler(handle handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := handle(w, r)
		if err == nil {
			return
		}
		if answer := toAPIError(err); answer != nil {
			replyError(w, answer, problems(err)...)
			return
		}
		s.Logger.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		replyError(w, &apiError{http.StatusInternalServerError, "internal_error", "The control plane hit an unexpected error."})
	})
}

// toAPIError returns nil for an error that is not the fault of the client.
func toAPIError(err error) *apiError {
	var answer *apiError
	var invalid *config.ValidationError
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &answer):
		return answer
	case errors.As(err, &invalid):
		return &apiError{http.StatusUnprocessableEntity, "invalid_configuration", "The configuration is not valid."}
	case errors.As(err, &tooLarge):
		return &apiError{http.StatusRequestEntityTooLarge, "too_large", "The request body is too large."}
	case errors.Is(err, store.ErrNotFound):
		return notFound("This object does not exist.")
	case errors.Is(err, store.ErrConflict):
		return &apiError{http.StatusConflict, "already_exists", "An object with this name already exists."}
	case errors.Is(err, store.ErrNotEmpty):
		return &apiError{http.StatusConflict, "not_empty", "The workspace has content, or a cluster serves it."}
	case errors.Is(err, store.ErrExternal):
		return &apiError{http.StatusConflict, "external", "The identity provider manages this user. Change the rights of their groups."}
	default:
		return cmp.Or(tooMany(err), toCertificateError(err), toGatewayError(err))
	}
}

// tooMany returns nil for an error that no wait repairs.
func tooMany(err error) *apiError {
	switch {
	case errors.Is(err, store.ErrTooManySignUps):
		return &apiError{http.StatusTooManyRequests, "too_many_sign_ups", "Too many people are signing up. Try again in an hour."}
	case errors.Is(err, store.ErrTooManyCodes):
		return &apiError{http.StatusTooManyRequests, "too_many_attempts", "Too many wrong codes. Wait before you try again, an hour at most."}
	case errors.Is(err, store.ErrTooManyEmails):
		return &apiError{http.StatusTooManyRequests, "too_many_codes", "Too many codes were sent. Use the last one, or try again in ten minutes."}
	default:
		return nil
	}
}

// toCertificateError is about the private keys that the control plane keeps.
func toCertificateError(err error) *apiError {
	switch {
	case errors.Is(err, store.ErrCertificateInUse):
		return &apiError{http.StatusConflict, "in_use", "A service of the workspace shows this certificate. Change the service first."}
	case errors.Is(err, store.ErrAuthorityInUse):
		return &apiError{http.StatusConflict, "in_use", "A workspace asks its clients for a certificate of this authority. Remove it from client_authorities first."}
	case errors.Is(err, store.ErrServerAuthorityInUse):
		return &apiError{http.StatusConflict, "in_use", "A service trusts this authority. Turn its workspace_authority off first."}
	case errors.Is(err, store.ErrFormerAuthority):
		return &apiError{http.StatusConflict, "former_authority", "The gateways still accept the authority before this one. Remove it first, once every server has a new certificate."}
	case errors.Is(err, store.ErrUnreadableAuthority):
		return &apiError{http.StatusConflict, "unreadable_authority", "The encryption.key of the control plane does not open the key of this authority. Give the file back, or replace the authority."}
	case errors.Is(err, store.ErrNoEncryptionKey):
		return &apiError{http.StatusConflict, "no_encryption_key", "The control plane has no encryption.key to protect a private key. Run soaigctl certs again, and restart it."}
	default:
		return nil
	}
}

// toGatewayError is about the gateways and their clusters.
func toGatewayError(err error) *apiError {
	switch {
	case errors.Is(err, store.ErrInUse):
		return &apiError{http.StatusConflict, "in_use", "Gateways of this cluster reported in the last hour. Stop them first."}
	case errors.Is(err, store.ErrConnected):
		return &apiError{http.StatusConflict, "connected", "A gateway with this name is connected. Stop it first."}
	case errors.Is(err, store.ErrSharedCertificate):
		return &apiError{http.StatusConflict, "shared_certificate", "Other gateways have the same certificate. Refuse it with soaigctl certs --revoke."}
	default:
		return nil
	}
}

func problems(err error) []config.Problem {
	var invalid *config.ValidationError
	if errors.As(err, &invalid) {
		return invalid.Problems
	}
	return nil
}

// invalidField reports one wrong field of a request.
func invalidField(path, message string) error {
	return &config.ValidationError{Problems: []config.Problem{{Path: path, Message: message}}}
}

// decode reads a document that has no JSON Schema.
func decode(r *http.Request, document any) error {
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(document); err != nil {
		return invalidField("", strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // the client is gone
}

func replyError(w http.ResponseWriter, e *apiError, problems ...config.Problem) {
	type body struct {
		Code     string           `json:"code"`
		Message  string           `json:"message"`
		Problems []config.Problem `json:"problems,omitempty"`
	}
	reply(w, e.status, map[string]body{"error": {Code: e.code, Message: e.message, Problems: problems}})
}
