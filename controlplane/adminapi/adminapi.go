// Package adminapi serves the REST API described in api/openapi.yaml. It is the
// only way to change the configuration.
package adminapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	maxBody      = 10 << 20
	defaultLimit = 100
	maxLimit     = 1000
	// A data plane is offline after three missed reports.
	offlineAfter = 30 * time.Second
)

// Store is what the API needs from the database.
type Store interface {
	Ping(context.Context) error
	Workspaces(context.Context) ([]store.Workspace, error)
	Workspace(context.Context, string) (store.Workspace, error)
	CreateWorkspace(context.Context, string) (store.Workspace, error)
	DeleteWorkspace(context.Context, string) error
	List(ctx context.Context, workspace string, kind config.Kind, after string, limit int) ([]config.Entity, error)
	Get(ctx context.Context, workspace string, kind config.Kind, ref string) (config.Entity, error)
	Create(context.Context, config.Entity) (config.Entity, error)
	Put(context.Context, config.Entity) (config.Entity, error)
	Delete(ctx context.Context, workspace string, kind config.Kind, name string) error
	Apply(ctx context.Context, d *config.Declaration, dryRun bool) ([]config.Change, error)
	LatestSnapshot(context.Context) (store.Snapshot, error)
	DataPlanes(context.Context) ([]store.DataPlane, error)
}

// Options configures the API.
type Options struct {
	Store   Store
	Catalog *config.Catalog
	// Token is the bearer token of the administrator.
	Token   string
	OpenAPI []byte
	// Schemas holds the files that OpenAPI refers to, in schemas/.
	Schemas fs.FS
	Logger  *slog.Logger
	Now     func() time.Time
}

type server struct {
	Options
	tokenHash [32]byte
}

// New returns the HTTP handler of the API.
func New(options Options) http.Handler {
	if options.Now == nil {
		options.Now = time.Now
	}
	s := &server{Options: options, tokenHash: sha256.Sum256([]byte(options.Token))}

	api := http.NewServeMux()
	api.HandleFunc("GET /v1/workspaces", s.listWorkspaces)
	api.HandleFunc("POST /v1/workspaces", s.createWorkspace)
	api.HandleFunc("GET /v1/workspaces/{workspace}", s.getWorkspace)
	api.HandleFunc("DELETE /v1/workspaces/{workspace}", s.deleteWorkspace)
	api.HandleFunc("PUT /v1/workspaces/{workspace}/config", s.applyConfig)
	api.HandleFunc("GET /v1/workspaces/{workspace}/{collection}", s.listEntities)
	api.HandleFunc("POST /v1/workspaces/{workspace}/{collection}", s.createEntity)
	api.HandleFunc("GET /v1/workspaces/{workspace}/{collection}/{name}", s.getEntity)
	api.HandleFunc("PUT /v1/workspaces/{workspace}/{collection}/{name}", s.putEntity)
	api.HandleFunc("DELETE /v1/workspaces/{workspace}/{collection}/{name}", s.deleteEntity)
	api.HandleFunc("GET /v1/data-planes", s.listDataPlanes)
	api.HandleFunc("GET /v1/snapshot", s.getSnapshot)
	api.HandleFunc("GET /v1/plugins", s.listPlugins)

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.HandleFunc("GET /readyz", s.ready)
	root.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(options.OpenAPI)
	})
	root.Handle("GET /schemas/", http.FileServerFS(options.Schemas))
	root.Handle("/v1/", s.authenticate(api))
	root.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		replyError(w, http.StatusNotFound, "not_found", "There is nothing here.", nil)
	})
	return s.log(root)
}

// Middleware ----------------------------------------------------------------

func (s *server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		hash := sha256.Sum256([]byte(token))
		if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(hash[:], s.tokenHash[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="soaig"`)
			replyError(w, http.StatusUnauthorized, "unauthorized", "A valid administrator token is required.", nil)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r)
	})
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (s *server) log(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorded := &recorder{ResponseWriter: w, status: http.StatusOK}
		recorded.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(recorded, r)
		level := slog.LevelInfo
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			level = slog.LevelDebug
		}
		s.Logger.Log(r.Context(), level, "request", "method", r.Method, "path", r.URL.Path,
			"status", recorded.status, "duration", time.Since(start))
	})
}

// Responses -----------------------------------------------------------------

type errorBody struct {
	Code     string           `json:"code"`
	Message  string           `json:"message"`
	Problems []config.Problem `json:"problems,omitempty"`
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func replyError(w http.ResponseWriter, status int, code, message string, problems []config.Problem) {
	reply(w, status, map[string]errorBody{"error": {Code: code, Message: message, Problems: problems}})
}

func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *config.ValidationError
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &invalid):
		replyError(w, http.StatusUnprocessableEntity, "invalid_configuration", "The configuration is not valid.", invalid.Problems)
	case errors.As(err, &tooLarge):
		replyError(w, http.StatusRequestEntityTooLarge, "too_large", "The request body is too large.", nil)
	case errors.Is(err, store.ErrNotFound):
		replyError(w, http.StatusNotFound, "not_found", "This object does not exist.", nil)
	case errors.Is(err, store.ErrConflict):
		replyError(w, http.StatusConflict, "already_exists", "An object with this name already exists.", nil)
	case errors.Is(err, store.ErrNotEmpty):
		replyError(w, http.StatusConflict, "not_empty", "Delete the content of the workspace first.", nil)
	default:
		s.Logger.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		replyError(w, http.StatusInternalServerError, "internal_error", "The control plane hit an unexpected error.", nil)
	}
}

// render merges the metadata of an entity into its document.
func render(e config.Entity) map[string]any {
	document := map[string]any{}
	_ = json.Unmarshal(e.Spec, &document)
	document["id"] = e.ID
	document["workspace"] = e.Workspace
	document["created_at"] = e.CreatedAt
	document["updated_at"] = e.UpdatedAt
	return document
}

// Service -------------------------------------------------------------------

func (s *server) ready(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.Ping(r.Context()); err != nil {
		replyError(w, http.StatusServiceUnavailable, "database_unavailable", "The database does not answer.", nil)
		return
	}
	reply(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *server) getSnapshot(w http.ResponseWriter, r *http.Request) {
	snapshot, err := s.Store.LatestSnapshot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reply(w, http.StatusOK, snapshot)
}

func (s *server) listPlugins(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]any{"items": s.Catalog.Plugins()})
}

type dataPlane struct {
	store.DataPlane
	State string `json:"state"`
}

func (s *server) listDataPlanes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.Store.DataPlanes(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	snapshot, err := s.Store.LatestSnapshot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items := make([]dataPlane, len(nodes))
	for i, node := range nodes {
		state := "healthy"
		switch {
		case s.Now().Sub(node.LastSeenAt) > offlineAfter:
			state = "offline"
		case node.SnapshotVersion != snapshot.Version:
			state = "outdated"
		}
		items[i] = dataPlane{DataPlane: node, State: state}
	}
	reply(w, http.StatusOK, map[string]any{"items": items, "snapshot_version": snapshot.Version})
}

// Workspaces ----------------------------------------------------------------

func (s *server) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	workspaces, err := s.Store.Workspaces(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"items": workspaces})
}

func (s *server) createWorkspace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := json.Unmarshal(content, &body); err != nil || !config.ValidName(body.Name) {
		s.fail(w, r, &config.ValidationError{Problems: []config.Problem{{Path: "name", Message: "is not a valid name"}}})
		return
	}
	workspace, err := s.Store.CreateWorkspace(r.Context(), body.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reply(w, http.StatusCreated, workspace)
}

func (s *server) getWorkspace(w http.ResponseWriter, r *http.Request) {
	workspace, err := s.Store.Workspace(r.Context(), r.PathValue("workspace"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reply(w, http.StatusOK, workspace)
}

func (s *server) deleteWorkspace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("workspace")
	if name == config.DefaultWorkspace {
		replyError(w, http.StatusConflict, "protected", "The default workspace cannot be deleted.", nil)
		return
	}
	if err := s.Store.DeleteWorkspace(r.Context(), name); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) applyConfig(w http.ResponseWriter, r *http.Request) {
	content, err := io.ReadAll(r.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	declaration, err := s.Catalog.ParseFile(content)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	workspace := r.PathValue("workspace")
	if declaration.Workspace != workspace {
		s.fail(w, r, &config.ValidationError{Problems: []config.Problem{{Path: "workspace", Message: "does not match the URL"}}})
		return
	}
	if _, err := s.Store.Workspace(r.Context(), workspace); err != nil {
		s.fail(w, r, err)
		return
	}
	dryRun := r.URL.Query().Get("dry_run") == "true"
	changes, err := s.Store.Apply(r.Context(), declaration, dryRun)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if changes == nil {
		changes = []config.Change{}
	}
	reply(w, http.StatusOK, map[string]any{"dry_run": dryRun, "changes": changes})
}

// Entities ------------------------------------------------------------------

func (s *server) kind(w http.ResponseWriter, r *http.Request) (config.Kind, bool) {
	kind, ok := config.KindFromPlural(r.PathValue("collection"))
	if !ok {
		replyError(w, http.StatusNotFound, "not_found", "This collection does not exist.", nil)
	}
	return kind, ok
}

func (s *server) listEntities(w http.ResponseWriter, r *http.Request) {
	kind, ok := s.kind(w, r)
	if !ok {
		return
	}
	limit := defaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > maxLimit {
			replyError(w, http.StatusBadRequest, "bad_request", "limit must be between 1 and 1000.", nil)
			return
		}
		limit = value
	}
	workspace := r.PathValue("workspace")
	if _, err := s.Store.Workspace(r.Context(), workspace); err != nil {
		s.fail(w, r, err)
		return
	}
	// One more than asked tells whether another page follows.
	entities, err := s.Store.List(r.Context(), workspace, kind, r.URL.Query().Get("after"), limit+1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page := map[string]any{}
	if len(entities) > limit {
		entities = entities[:limit]
		page["next"] = entities[limit-1].Name
	}
	items := make([]map[string]any, len(entities))
	for i, e := range entities {
		items[i] = render(e)
	}
	page["items"] = items
	reply(w, http.StatusOK, page)
}

func (s *server) getEntity(w http.ResponseWriter, r *http.Request) {
	kind, ok := s.kind(w, r)
	if !ok {
		return
	}
	entity, err := s.Store.Get(r.Context(), r.PathValue("workspace"), kind, r.PathValue("name"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reply(w, http.StatusOK, render(entity))
}

func (s *server) createEntity(w http.ResponseWriter, r *http.Request) {
	kind, ok := s.kind(w, r)
	if !ok {
		return
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var token string
	if kind == config.KindKey {
		content, token = withGeneratedKey(content)
	}
	name, spec, err := s.Catalog.Normalize(kind, content)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entity, err := s.Store.Create(r.Context(), config.Entity{Workspace: r.PathValue("workspace"), Kind: kind, Name: name, Spec: spec})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	document := render(entity)
	if token != "" {
		w.Header().Set("Cache-Control", "no-store")
		document["key"] = token
	}
	reply(w, http.StatusCreated, document)
}

func (s *server) putEntity(w http.ResponseWriter, r *http.Request) {
	kind, ok := s.kind(w, r)
	if !ok {
		return
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name, spec, err := s.Catalog.Normalize(kind, content)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if name != r.PathValue("name") {
		s.fail(w, r, &config.ValidationError{Problems: []config.Problem{{Path: "name", Message: "does not match the URL"}}})
		return
	}
	entity, err := s.Store.Put(r.Context(), config.Entity{Workspace: r.PathValue("workspace"), Kind: kind, Name: name, Spec: spec})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reply(w, http.StatusOK, render(entity))
}

func (s *server) deleteEntity(w http.ResponseWriter, r *http.Request) {
	kind, ok := s.kind(w, r)
	if !ok {
		return
	}
	if err := s.Store.Delete(r.Context(), r.PathValue("workspace"), kind, r.PathValue("name")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// withGeneratedKey adds the hash of a new key to a document that has none.
// Anything else is left to the validation.
func withGeneratedKey(content []byte) ([]byte, string) {
	var document map[string]any
	if json.Unmarshal(content, &document) != nil || document == nil {
		return content, ""
	}
	if _, provided := document["sha256"]; provided {
		return content, ""
	}
	key, hash := apikey.Generate()
	document["sha256"] = hash
	completed, err := json.Marshal(document)
	if err != nil {
		return content, ""
	}
	return completed, key
}
