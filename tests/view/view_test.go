// Package view tests the interface of the mcp plugin in a browser.
package view

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"
)

// browser returns the path of Chrome or Chromium. CI must have one.
func browser(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	if os.Getenv("CI") != "" {
		t.Fatal("no browser")
	}
	t.Skip("needs Chrome or Chromium")
	return ""
}

// The page host.html plays the chat application: it opens the interface, talks
// to it, checks what it shows and sends the failures back.
func TestView(t *testing.T) {
	path := browser(t)
	report := make(chan string, 1)
	pages := http.NewServeMux()
	pages.HandleFunc("GET /{$}", serve("host.html"))
	pages.HandleFunc("GET /view", serve("../../plugins/mcp/view.html"))
	pages.HandleFunc("POST /report", func(_ http.ResponseWriter, r *http.Request) {
		failures, _ := io.ReadAll(r.Body)
		report <- string(failures)
	})
	server := httptest.NewServer(pages)
	defer server.Close()

	// Not t.TempDir: the processes of Chrome may write there while they stop.
	profile, err := os.MkdirTemp("", "soaig-view")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(profile) }()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	// The sandbox of Chrome does not start in a container. The pages are ours.
	chrome := exec.CommandContext(ctx, path, "--headless", "--no-sandbox", "--disable-gpu", "--no-first-run",
		"--user-data-dir="+profile, server.URL)
	if err := chrome.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = chrome.Wait()
	}()
	select {
	case failures := <-report:
		if failures != "" {
			t.Errorf("the interface does not show what is expected:\n%s", failures)
		}
	case <-ctx.Done():
		t.Error("the browser did not answer")
	}
}

func serve(file string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, file) }
}
