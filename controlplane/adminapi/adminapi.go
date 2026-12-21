// Package adminapi serves the REST API described in api/openapi.yaml. It is the
// only way to change the configuration.
package adminapi

import (
	"context"
	"crypto/sha256"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/portal"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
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
	// Portal serves the admin portal under portal.Path, if any.
	Portal http.Handler
	Logger *slog.Logger
	Now    func() time.Time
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
	for pattern, handle := range map[string]handlerFunc{
		"GET /v1/workspaces":                                    s.listWorkspaces,
		"POST /v1/workspaces":                                   s.createWorkspace,
		"GET /v1/workspaces/{workspace}":                        s.getWorkspace,
		"DELETE /v1/workspaces/{workspace}":                     s.deleteWorkspace,
		"PUT /v1/workspaces/{workspace}/config":                 s.applyConfig,
		"GET /v1/workspaces/{workspace}/{collection}":           s.listEntities,
		"POST /v1/workspaces/{workspace}/{collection}":          s.createEntity,
		"GET /v1/workspaces/{workspace}/{collection}/{name}":    s.getEntity,
		"PUT /v1/workspaces/{workspace}/{collection}/{name}":    s.putEntity,
		"DELETE /v1/workspaces/{workspace}/{collection}/{name}": s.deleteEntity,
		"GET /v1/data-planes":                                   s.listDataPlanes,
		"GET /v1/snapshot":                                      s.getSnapshot,
		"GET /v1/plugins":                                       s.listPlugins,
	} {
		api.Handle(pattern, s.handler(handle))
	}

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.Handle("GET /readyz", s.handler(s.ready))
	root.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(options.OpenAPI)
	})
	root.Handle("GET /schemas/", http.FileServerFS(options.Schemas))
	root.Handle("/v1/", s.authenticate(api))
	if options.Portal != nil {
		root.Handle("GET "+portal.Path, options.Portal)
		root.Handle("GET /{$}", http.RedirectHandler(portal.Path, http.StatusFound))
	}
	root.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		replyError(w, notFound("There is nothing here."))
	})
	return s.log(root)
}
