// Package testkube plays the API server of a Kubernetes cluster in tests.
package testkube

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Namespace is the one of the pod under test.
const Namespace = "soaig"

const accountToken = "token-of-the-pod-under-test"

// API is a cluster that knows a few objects and tokens.
type API struct {
	Server     string // host:port
	AccountDir string // account of the pod under test

	mu sync.Mutex
	// Objects are the stored documents, by "kind/name".
	objects map[string]map[string]any
	// Reviews are the "status" documents of TokenReview, by token.
	reviews map[string]string
	// protected are the objects that nobody may change.
	protected map[string]bool
	// handlers answer for some paths.
	handlers map[string]http.HandlerFunc
	// failure answers instead of the API when it is not nil.
	failure http.HandlerFunc
}

// New starts a cluster that stops with the test.
func New(t testing.TB) *API {
	t.Helper()
	api := &API{AccountDir: t.TempDir(), objects: map[string]map[string]any{}, reviews: map[string]string{}, protected: map[string]bool{}, handlers: map[string]http.HandlerFunc{}}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	api.Server = server.Listener.Addr().String()
	authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	for name, content := range map[string]string{"ca.crt": string(authority), "namespace": Namespace, "token": accountToken + "\n"} {
		if err := os.WriteFile(filepath.Join(api.AccountDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return api
}

// Review sets the status that the review of a token returns.
func (a *API) Review(token, status string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reviews[token] = status
}

// Fail replaces every answer. nil repairs the API.
func (a *API) Fail(answer http.HandlerFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failure = answer
}

// Handle answers the requests of one method and path. It may last, as a watch does.
func (a *API) Handle(method, path string, answer http.HandlerFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.handlers[method+" "+path] = answer
}

func (a *API) handler(r *http.Request) http.HandlerFunc {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failure != nil || r.Header.Get("Authorization") != "Bearer "+accountToken {
		return nil
	}
	return a.handlers[r.Method+" "+r.URL.Path]
}

// Protect refuses the changes of an object that exists, such as "secrets/name".
func (a *API) Protect(object string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.protected[object] = true
}

// Data returns the data of an object such as "secrets/name", nil if there is none.
func (a *API) Data(object string) map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	data, _ := a.objects[object]["data"].(map[string]any)
	return data
}

// Put stores an object such as "secrets/name".
func (a *API) Put(object string, data map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.objects[object] = map[string]any{"data": data}
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if answer := a.handler(r); answer != nil {
		answer(w, r)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case r.Header.Get("Authorization") != "Bearer "+accountToken:
		reply(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized"})
	case a.failure != nil:
		a.failure(w, r)
	case r.URL.Path == "/apis/authentication.k8s.io/v1/tokenreviews":
		a.review(w, r)
	default:
		a.object(w, r)
	}
}

func (a *API) review(w http.ResponseWriter, r *http.Request) {
	var review struct {
		Spec struct{ Token string }
	}
	_ = json.NewDecoder(r.Body).Decode(&review)
	status, ok := a.reviews[review.Spec.Token]
	if !ok {
		status = `{"error":"unknown token"}`
	}
	reply(w, http.StatusCreated, map[string]any{"status": json.RawMessage(status)})
}

func (a *API) object(w http.ResponseWriter, r *http.Request) {
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/namespaces/"+Namespace+"/")
	if !ok {
		reply(w, http.StatusForbidden, map[string]any{"message": "forbidden"})
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	if r.Method == http.MethodPost {
		metadata, _ := body["metadata"].(map[string]any)
		name, _ := metadata["name"].(string)
		path += "/" + name
	}
	found := a.objects[path]
	switch {
	case r.Method == http.MethodGet && found == nil:
		reply(w, http.StatusNotFound, map[string]any{"message": path + " not found"})
		return
	case r.Method == http.MethodPost && found != nil:
		reply(w, http.StatusConflict, map[string]any{"message": path + " already exists"})
		return
	case r.Method != http.MethodGet && a.protected[path]:
		reply(w, http.StatusForbidden, map[string]any{"message": "forbidden"})
		return
	case r.Method != http.MethodGet:
		a.objects[path] = body
	}
	reply(w, http.StatusOK, a.objects[path])
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
