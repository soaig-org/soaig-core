package waf_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/waf"
)

const (
	settings = `{"paranoia_level":1,"threshold":5,"timeout":2000}`
	attack   = "GET /?a=1%27%20OR%20%271%27=%271 HTTP/1.1\nhost: a.test\n\n"
)

var silent = slog.New(slog.DiscardHandler)

func TestHandler(t *testing.T) {
	handler := waf.Handler(silent)
	for name, test := range map[string]struct {
		settings, message string
		status            int
	}{
		"attack":               {settings, attack, 200},
		"no settings":          {"", attack, 400},
		"not a request":        {settings, "GET", 400},
		"too large":            {settings, attack + strings.Repeat("a", 2<<20), 400},
		"exception of nothing": {`{"timeout":2000,"exceptions":[{"rule":942100,"field":"NOTHING"}]}`, attack, 500},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.message))
			r.Header.Set(waf.SettingsHeader, test.settings)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != test.status {
				t.Errorf("got %d %s, want %d", w.Code, w.Body, test.status)
			}
		})
	}
}

func TestHandlerLimitsTheRules(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("GET /?a=<script>alert(1)</script>%27%20OR%201=1--;cat%20/etc/passwd HTTP/1.0\n\n"))
	r.Header.Set(waf.SettingsHeader, `{"paranoia_level":4,"threshold":5,"timeout":2000}`)
	w := httptest.NewRecorder()
	waf.Handler(silent).ServeHTTP(w, r)
	var verdict waf.Verdict
	if err := json.Unmarshal(w.Body.Bytes(), &verdict); err != nil || len(verdict.Rules) != 10 {
		t.Errorf("got %s", w.Body)
	}
}

func TestHandlerRefusesToStartTooLate(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	handler := waf.Handler(silent)
	runtime.GOMAXPROCS(2)

	// The first inspection compiles the rules, which takes longer than this timeout.
	statuses := make(chan int, 2)
	for range cap(statuses) {
		go func() {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(attack))
			r.Header.Set(waf.SettingsHeader, `{"paranoia_level":1,"threshold":5,"timeout":40}`)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			statuses <- w.Code
		}()
	}
	if first, second := <-statuses, <-statuses; first != 503 || second != 200 {
		t.Errorf("got %d then %d, want 503 then 200", first, second)
	}
}

func TestRun(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "waf.sock")
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- waf.Run(ctx, socket, silent) }()

	client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	defer client.CloseIdleConnections()
	send := func() (*http.Response, error) {
		r, _ := http.NewRequest(http.MethodPost, "http://waf/", strings.NewReader(attack))
		r.Header.Set(waf.SettingsHeader, settings)
		return client.Do(r)
	}
	response, err := send()
	for deadline := time.Now().Add(10 * time.Second); err != nil && time.Now().Before(deadline); response, err = send() {
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if !strings.Contains(string(body), `"status":403`) || !strings.Contains(string(body), "942100") {
		t.Errorf("got %s", body)
	}
	stop()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

func TestRunFails(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The first cannot be removed, the second cannot be opened.
	for _, socket := range []string{folder, filepath.Join(folder, "missing", "waf.sock")} {
		if err := waf.Run(context.Background(), socket, silent); err == nil {
			t.Errorf("%s is not a socket", socket)
		}
	}
}
