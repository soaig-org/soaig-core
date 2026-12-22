package portal_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/soaig-org/soaig-core/controlplane/portal"
)

var files = fstest.MapFS{
	"index.html":        {Data: []byte("the portal")},
	"favicon.svg":       {Data: []byte("<svg/>")},
	"assets/app-1a2.js": {Data: []byte("run()")},
}

func get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	handler, err := portal.Open(files)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	return response
}

func TestFiles(t *testing.T) {
	for _, test := range []struct{ path, body, contentType, cache string }{
		{"/portal/", "the portal", "text/html", "no-cache"},
		{"/portal/w/default/routes/orders", "the portal", "text/html", "no-cache"},
		{"/portal/favicon.svg", "<svg/>", "image/svg+xml", "no-cache"},
		{"/portal/assets/app-1a2.js", "run()", "text/javascript", "public, max-age=31536000, immutable"},
	} {
		response := get(t, test.path)
		if response.Code != http.StatusOK || response.Body.String() != test.body {
			t.Errorf("%s: got %d %s", test.path, response.Code, response.Body)
		}
		if got := response.Header().Get("Content-Type"); !strings.HasPrefix(got, test.contentType) {
			t.Errorf("%s is %s", test.path, got)
		}
		if got := response.Header().Get("Cache-Control"); got != test.cache {
			t.Errorf("%s is kept as %q", test.path, got)
		}
		if got := response.Header().Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'none'") {
			t.Errorf("%s has the policy %q", test.path, got)
		}
	}
}

// A browser that asks for a file of the previous version must not run a page
// instead, and the list of the files is of no use to anyone.
func TestMissingAssets(t *testing.T) {
	for _, path := range []string{"/portal/assets/app-old.js", "/portal/assets/"} {
		if response := get(t, path); response.Code != http.StatusNotFound {
			t.Errorf("%s: got %d", path, response.Code)
		}
	}
}

func TestOpenRefusesAnEmptyFolder(t *testing.T) {
	if _, err := portal.Open(fstest.MapFS{}); err == nil {
		t.Error("a folder without portal is accepted")
	}
}
