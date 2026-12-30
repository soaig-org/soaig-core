// Package portal serves the admin portal: static files, built from the
// soaig-portal repository. The portal has no access of its own, it calls the
// Admin API like any other client.
package portal

import (
	"io/fs"
	"net/http"
	"strings"
)

// Path is where the portal is served. Its files are built for this address.
const Path = "/portal/"

const index = "index.html"

// securityPolicy only allows what the portal ships, and calls to the Admin API
// beside it. The logos of the plugins are images in data: addresses, where a browser
// runs no script and loads nothing else.
const securityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
	"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Open checks that files holds a portal, and returns its handler.
func Open(files fs.FS) (http.Handler, error) {
	if _, err := fs.Stat(files, index); err != nil {
		return nil, err
	}
	return handler(files), nil
}

func handler(files fs.FS) http.Handler {
	server := http.StripPrefix(strings.TrimSuffix(Path, "/"), http.FileServerFS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, Path)
		isAsset := strings.HasPrefix(name, "assets/")
		if info, err := fs.Stat(files, name); err != nil || !info.Mode().IsRegular() {
			if isAsset {
				http.NotFound(w, r)
				return
			}
			// The address of a page: the portal reads it in the browser.
			r = r.Clone(r.Context())
			r.URL.Path, r.URL.RawPath = Path, ""
		}
		header := w.Header()
		header.Set("Content-Security-Policy", securityPolicy)
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cache-Control", cacheControl(isAsset))
		server.ServeHTTP(w, r)
	})
}

// cacheControl relies on the hash in the name of each asset. The other files
// change with the version of the control plane.
func cacheControl(isAsset bool) string {
	if isAsset {
		return "public, max-age=31536000, immutable"
	}
	return "no-cache"
}
