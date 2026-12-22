package adminapi

import (
	"log/slog"
	"net/http"
	"time"
)

const maxBodyBytes = 10 << 20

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
		next.ServeHTTP(recorded, r)
		level := slog.LevelInfo
		if isProbe(r.URL.Path) {
			level = slog.LevelDebug
		}
		s.Logger.Log(r.Context(), level, "request", "method", r.Method, "path", r.URL.Path,
			"client", s.Addresses.client(r).String(), "status", recorded.status, "duration", time.Since(start))
	})
}
