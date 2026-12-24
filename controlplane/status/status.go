// Package status serves the public status pages: what the customers of a team may know of
// its services. Anybody may ask for them, on the port of the Admin API: they come from
// memory, and hold nothing but what the administrator chose to show.
package status

import (
	"bytes"
	"context"
	"embed"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// Path is the only one that a proxy has to open to the public.
const Path = "/status/"

const (
	stylesheet = "style.css"
	// freshness is how long an answer is used again. The database never sees the public.
	freshness = 10 * time.Second
	// loadTimeout is far above what the database needs.
	loadTimeout = 10 * time.Second
)

const securityPolicy = "default-src 'none'; style-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

//go:embed page.html style.css
var files embed.FS

var layout = template.Must(template.ParseFS(files, "page.html"))

// Store is what the pages read.
type Store interface {
	StatusPages(context.Context) ([]store.StatusPage, error)
	List(ctx context.Context, workspace string, kind config.Kind, after string, limit int) ([]config.Entity, error)
	Clusters(context.Context) ([]store.Cluster, error)
	DataPlanes(context.Context) ([]store.DataPlane, error)
	ProblemsSince(ctx context.Context, kind, workspace string, since time.Time) ([]store.Problem, error)
	WatchedHours(context.Context) ([]time.Time, error)
}

type server struct {
	store  Store
	now    func() time.Time
	logger *slog.Logger

	mutex    sync.Mutex
	loadedAt time.Time
	// pages holds every page by token, and by language. A wrong token costs one look here.
	pages map[string]map[string][]byte
	// failure is why there is none. It is kept as long as the pages would be.
	failure error
}

// New returns the handler of everything under Path.
func New(s Store, now func() time.Time, logger *slog.Logger) http.Handler {
	h := &server{store: s, now: now, logger: logger}
	mux := http.NewServeMux()
	mux.Handle("GET "+Path+stylesheet, http.StripPrefix(Path, http.FileServerFS(files)))
	mux.HandleFunc("GET "+Path+"{token}", h.show)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", securityPolicy)
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("X-Content-Type-Options", "nosniff")
		// Who has the link chooses who else receives it.
		header.Set("X-Robots-Tag", "noindex")
		mux.ServeHTTP(w, r)
	})
}

func (s *server) show(w http.ResponseWriter, r *http.Request) {
	pages, err := s.current(r.Context())
	if err != nil {
		http.Error(w, "The status is not available now.", http.StatusServiceUnavailable)
		return
	}
	languages, exists := pages[r.PathValue("token")]
	if !exists {
		http.NotFound(w, r)
		return
	}
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "public, max-age=10")
	header.Set("Vary", "Accept-Language")
	header.Set("Refresh", "60")
	first, _, _ := strings.Cut(r.Header.Get("Accept-Language"), ",")
	_, _ = w.Write(languages[wordsFor(first).Code])
}

// current returns the pages, that one request at a time builds again when they are old.
func (s *server) current(ctx context.Context) (map[string]map[string][]byte, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if now := s.now(); now.Sub(s.loadedAt) >= freshness {
		// The one who leaves must not fail the others.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()
		s.pages, s.failure = s.build(ctx, now)
		// After the build: a slow database would otherwise be read again at once.
		s.loadedAt = s.now()
		if s.failure != nil {
			s.logger.Error("cannot read the status pages", "error", s.failure)
		}
	}
	return s.pages, s.failure
}

func (s *server) build(ctx context.Context, now time.Time) (map[string]map[string][]byte, error) {
	list, err := s.store.StatusPages(ctx)
	if err != nil {
		return nil, err
	}
	pages := make(map[string]map[string][]byte, len(list))
	for _, p := range list {
		known, err := gather(ctx, s.store, p.Workspace, now)
		if err != nil {
			return nil, err
		}
		pages[p.Token] = map[string][]byte{}
		for _, w := range []*words{&english, &french} {
			var text bytes.Buffer
			if err := layout.Execute(&text, compose(p, known, w)); err != nil {
				return nil, err
			}
			pages[p.Token][w.Code] = text.Bytes()
		}
	}
	return pages, nil
}
