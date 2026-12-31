// Package acmeserver lets the servers of the services ask for their certificates, with ACME
// (RFC 8555).
//
// Each service has its own directory. A client proves that it serves this service with the
// secret that an editor gave it (external account binding), so an order needs no proof over
// the network: it is ready at once, for the host of the service and nothing else.
package acmeserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// Path is where the directories are.
const Path = "/acme/"

// maxBody is far above a certificate request with an RSA key.
const maxBody = 64 << 10

// Store keeps the clients and their orders.
type Store interface {
	NewRenewalNonce() (string, error)
	UseRenewalNonce(ctx context.Context, nonce string) error
	RenewalSecret(ctx context.Context, workspace, service, keyID string) ([]byte, error)
	SaveRenewalAccount(ctx context.Context, keyID, thumbprint string, public []byte) error
	RenewalAccountKey(context.Context, store.RenewalAccount) ([]byte, error)
	CreateRenewalOrder(ctx context.Context, account store.RenewalAccount, host string) (store.RenewalOrder, error)
	RenewalOrder(ctx context.Context, account store.RenewalAccount, id string) (store.RenewalOrder, error)
	FinishRenewalOrder(ctx context.Context, account store.RenewalAccount, id string, public any) (store.RenewalOrder, error)
}

type server struct {
	store  Store
	logger *slog.Logger
}

// Directory returns the path of the directory of a service.
func Directory(workspace, service string) string {
	return Path + workspace + "/" + service + "/directory"
}

// New returns the handler of Path.
func New(s Store, logger *slog.Logger) http.Handler {
	server := &server{s, logger}
	mux := http.NewServeMux()
	const root = Path + "{workspace}/{service}"
	mux.Handle("GET "+root+"/directory", server.handler(server.directory))
	mux.Handle("GET "+root+"/nonce", server.handler(server.nonce))
	mux.Handle("POST "+root+"/account", server.handler(server.openAccount))
	mux.Handle("POST "+root+"/account/{account}", server.signed(server.account))
	mux.Handle("POST "+root+"/orders", server.signed(server.createOrder))
	mux.Handle("POST "+root+"/orders/{order}", server.signed(server.order))
	mux.Handle("POST "+root+"/orders/{order}/authorization", server.signed(server.authorization))
	mux.Handle("POST "+root+"/orders/{order}/finalize", server.signed(server.finalize))
	mux.Handle("POST "+root+"/orders/{order}/certificate", server.signed(server.certificate))
	mux.Handle("POST "+root+"/unsupported", server.signed(unsupported))
	mux.Handle(Path, server.handler(func(http.ResponseWriter, *http.Request) error {
		return &problem{http.StatusNotFound, "malformed", "There is nothing here."}
	}))
	return mux
}

// address builds the addresses of the answers. ACME only speaks HTTPS, and a proxy in front
// of the control plane keeps the host.
func address(r *http.Request, path string) string {
	return "https://" + r.Host + Path + r.PathValue("workspace") + "/" + r.PathValue("service") + path
}

// directory says the same for a service that does not exist: only a client that knows a
// secret learns more.
func (s *server) directory(w http.ResponseWriter, r *http.Request) error {
	reply(w, http.StatusOK, map[string]any{
		"newNonce": address(r, "/nonce"), "newAccount": address(r, "/account"), "newOrder": address(r, "/orders"),
		// Every directory names these two.
		"revokeCert": address(r, "/unsupported"), "keyChange": address(r, "/unsupported"),
		"meta": map[string]any{"externalAccountRequired": true},
	})
	return nil
}

func (s *server) nonce(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodHead {
		w.WriteHeader(http.StatusNoContent)
	}
	return nil
}

func unsupported(http.ResponseWriter, *http.Request, call) error {
	return &problem{http.StatusForbidden, "unauthorized", "An editor of the workspace revokes the certificates and changes the secret, in the portal of Soaig."}
}

// problem is an error of ACME, see RFC 8555, section 6.7.
type problem struct {
	status       int
	kind, detail string
}

func (p *problem) Error() string { return p.detail }

func malformed(detail string) error { return &problem{http.StatusBadRequest, "malformed", detail} }

// toProblem returns nil for an error that is not the fault of the client.
func toProblem(err error) *problem {
	var known *problem
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &known):
		return known
	case errors.As(err, &tooLarge):
		return &problem{http.StatusRequestEntityTooLarge, "malformed", "The request is too large."}
	case errors.Is(err, store.ErrNotFound):
		return &problem{http.StatusNotFound, "malformed", "This object does not exist, or the workspace has no authority any more."}
	case errors.Is(err, store.ErrTooManyOrders):
		return &problem{http.StatusTooManyRequests, "rateLimited", "This service asked for too many certificates today. Check that the client keeps the one that it receives."}
	case errors.Is(err, store.ErrNoEncryptionKey):
		return &problem{http.StatusServiceUnavailable, "serverInternal", "This control plane has no encryption.key, so it signs nothing."}
	case errors.Is(err, store.ErrHostChanged):
		return &problem{http.StatusForbidden, "orderNotReady", "The host of the service changed. Begin another order."}
	default:
		return nil
	}
}

// handler gives a nonce with each answer, and writes the errors.
func (s *server) handler(handle func(http.ResponseWriter, *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		nonce, err := s.store.NewRenewalNonce()
		if err == nil {
			w.Header().Set("Replay-Nonce", nonce)
			w.Header().Set("Link", "<"+address(r, "/directory")+`>;rel="index"`)
			err = handle(w, r)
		}
		if err == nil {
			return
		}
		answer := toProblem(err)
		if answer == nil {
			s.logger.ErrorContext(r.Context(), "ACME request failed", "path", r.URL.Path, "error", err)
			answer = &problem{http.StatusInternalServerError, "serverInternal", "The control plane could not answer. Its logs say why."}
		}
		w.Header().Set("Content-Type", "application/problem+json")
		write(w, answer.status, map[string]any{"type": "urn:ietf:params:acme:error:" + answer.kind, "detail": answer.detail, "status": answer.status})
	})
}

func reply(w http.ResponseWriter, status int, document any) {
	w.Header().Set("Content-Type", "application/json")
	write(w, status, document)
}

func write(w http.ResponseWriter, status int, document any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(document) // the client left
}
