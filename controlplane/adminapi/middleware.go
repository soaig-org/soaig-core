package adminapi

import (
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

const maxBodyBytes = 10 << 20

// hstsPolicy lasts a year. The other names of the domain decide for themselves.
const hstsPolicy = "max-age=31536000"

// recorder remembers the status of a response, for the log.
type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// log writes one line for each request. Probes are too frequent for the default
// level.
func (s *server) log(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorded := &recorder{ResponseWriter: w, status: http.StatusOK}
		recorded.Header().Set("X-Content-Type-Options", "nosniff")
		if s.HSTS && s.isHTTPS(r) {
			recorded.Header().Set("Strict-Transport-Security", hstsPolicy)
		}
		next.ServeHTTP(recorded, r)
		level := slog.LevelInfo
		if isOpen(r.URL.Path) {
			level = slog.LevelDebug
		}
		s.Logger.Log(r.Context(), level, "request", "method", r.Method, "path", r.URL.Path,
			"client", s.Addresses.client(r).String(), "status", recorded.status, "duration", time.Since(start))
	})
}

// refuseClear stops a browser of another machine that comes in HTTP, where anybody on the way
// reads the passwords. Only the browser knows it, behind a proxy that is not known here: it
// says it in Origin, with everything that it sends. Scripts send no Origin. What only reads
// passes: the page has to open, to explain the refusal.
func (s *server) refuseClear(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.HTTPSOnly && r.Method != http.MethodGet && isClear(r.Header.Get("Origin")) {
			s.Logger.WarnContext(r.Context(), "browser refused in HTTP: put HTTPS in front of the portal", "client", s.Addresses.client(r).String())
			replyError(w, &apiError{http.StatusForbidden, "https_required", "Open the portal in HTTPS: in HTTP, anybody on the way reads the passwords."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isClear tells whether a page came in HTTP from another machine than the one of the browser.
func isClear(origin string) bool {
	page, err := url.Parse(origin)
	return err == nil && page.Scheme == "http" && !isLocal(page.Host)
}
