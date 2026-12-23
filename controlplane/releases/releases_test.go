package releases_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/releases"
)

// github answers in place of the real one.
type github struct {
	status   int
	body     string
	err      error
	requests []*http.Request
}

func (g *github) RoundTrip(r *http.Request) (*http.Response, error) {
	g.requests = append(g.requests, r)
	if g.err != nil {
		return nil, g.err
	}
	return &http.Response{StatusCode: g.status, Status: http.StatusText(g.status), Body: io.NopCloser(strings.NewReader(g.body))}, nil
}

func (g *github) publish(tag string) {
	*g = github{status: 200, body: `{"tag_name":"` + tag + `"}`, requests: g.requests}
}

// start runs a checker until the end of the test, on the clock of synctest.
func start(t *testing.T, running string, g *github) (*releases.Checker, *bytes.Buffer) {
	t.Helper()
	logs := &bytes.Buffer{}
	checker := releases.New(running, g, slog.New(slog.NewTextHandler(logs, nil)))
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	go checker.Run(ctx)
	synctest.Wait()
	return checker, logs
}

func TestNewer(t *testing.T) {
	for _, test := range []struct{ running, latest, want string }{
		{"0.4.0", "v0.5.0", "0.5.0"},
		{"0.9.0", "v0.10.0", "0.10.0"},
		{"0.4.0", "v0.4.0", ""},
		{"0.5.0", "v0.4.0", ""},
		{"0.4.0", "v0.5.0-rc.1", ""},
		{"0.4.0", "nightly", ""},
		{"0.4.0", "v1", ""},
	} {
		synctest.Test(t, func(t *testing.T) {
			g := &github{}
			g.publish(test.latest)
			checker, _ := start(t, test.running, g)
			got := checker.Newer()
			if test.want == "" {
				if got != nil {
					t.Errorf("%+v: got %+v", test, got)
				}
				return
			}
			want := releases.Release{Version: test.want, URL: "https://github.com/soaig-org/soaig-core/releases/tag/v" + test.want}
			if got == nil || *got != want {
				t.Errorf("%+v: got %+v", test, got)
			}
		})
	}
}

func TestDevelopmentVersionsAskNothing(t *testing.T) {
	for _, running := range []string{"0.4.0-dev", "0.5.0-rc.1", "main", ""} {
		synctest.Test(t, func(t *testing.T) {
			g := &github{}
			g.publish("v9.0.0")
			checker, _ := start(t, running, g)
			if len(g.requests) != 0 || checker.Newer() != nil {
				t.Errorf("%q: %d requests, %+v", running, len(g.requests), checker.Newer())
			}
		})
	}
}

func TestAsksOnceADayWithoutTheVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &github{}
		g.publish("v0.4.0")
		checker, _ := start(t, "0.4.0", g)
		g.publish("v0.5.0")
		time.Sleep(23 * time.Hour)
		if len(g.requests) != 1 {
			t.Errorf("%d requests on the first day", len(g.requests))
		}
		time.Sleep(2 * time.Hour)
		if len(g.requests) != 2 || checker.Newer() == nil {
			t.Errorf("%d requests, %+v", len(g.requests), checker.Newer())
		}
		request := g.requests[0]
		if request.URL.String() != "https://api.github.com/repos/soaig-org/soaig-core/releases/latest" ||
			len(request.Header) != 1 || request.UserAgent() != "soaig" {
			t.Errorf("got %s %v", request.URL, request.Header)
		}
	})
}

func TestFailures(t *testing.T) {
	for name, failure := range map[string]github{
		"no network":  {err: errors.New("no route to host")},
		"too many":    {status: http.StatusTooManyRequests},
		"not JSON":    {status: 200, body: "<html>"},
		"strange tag": {status: 200, body: `{"tag_name":"v9\" onclick"}`},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := &github{}
				g.publish("v0.5.0")
				checker, logs := start(t, "0.4.0", g)

				failure.requests = g.requests
				*g = failure
				time.Sleep(30 * time.Hour)
				synctest.Wait()
				if count := strings.Count(logs.String(), "SOAIG_UPDATE_CHECK=off"); count != 1 {
					t.Errorf("%d lines in the log:\n%s", count, logs)
				}
				if checker.Newer() == nil {
					t.Error("a failure forgets the release")
				}

				g.publish("v0.6.0")
				time.Sleep(time.Hour)
				synctest.Wait()
				if newer := checker.Newer(); newer.Version != "0.6.0" {
					t.Errorf("an hour later: %+v", newer)
				}
			})
		})
	}
}
