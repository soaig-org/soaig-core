// Package releases tells whether a newer Soaig is published on GitHub.
package releases

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"golang.org/x/mod/semver"
)

const (
	// latestURL never answers a draft nor a pre-release.
	latestURL = "https://api.github.com/repos/soaig-org/soaig-core/releases/latest"
	pageURL   = "https://github.com/soaig-org/soaig-core/releases/tag/"

	period         = 24 * time.Hour
	retryAfter     = time.Hour
	requestTimeout = 10 * time.Second
	// maxAnswer is far above the size of the longest release notes.
	maxAnswer = 1 << 20
)

// Release is a published version of Soaig.
type Release struct {
	Version string `json:"version"`
	// URL is the page with the release notes.
	URL string `json:"url"`
}

// Checker asks GitHub once a day for the last release.
type Checker struct {
	running string
	http    *http.Client
	logger  *slog.Logger
	newer   atomic.Pointer[Release]
}

// New returns a checker for the version that runs. Nothing is asked before Run.
func New(running string, transport http.RoundTripper, logger *slog.Logger) *Checker {
	return &Checker{
		running: "v" + running,
		http:    &http.Client{Transport: transport, Timeout: requestTimeout},
		logger:  logger,
	}
}

// Newer returns the last release when it is newer than the version that runs,
// nil otherwise.
func (c *Checker) Newer() *Release { return c.newer.Load() }

// Run checks until ctx ends. A development version or a pre-release is not
// compared: whoever runs one follows the project more closely than its releases.
func (c *Checker) Run(ctx context.Context) {
	if !isFinal(c.running) {
		return
	}
	failing := false
	for {
		wait := period
		err := c.check(ctx)
		if err != nil {
			wait = retryAfter
		}
		// Said once: a network without Internet access fails every time.
		if err != nil && !failing && ctx.Err() == nil {
			c.logger.Info("cannot look for a newer release, SOAIG_UPDATE_CHECK=off stops trying", "error", err)
		}
		failing = err != nil
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (c *Checker) check(ctx context.Context) error {
	tag, err := c.latestTag(ctx)
	if err != nil {
		return err
	}
	if !isFinal(tag) {
		return fmt.Errorf("the last release has an unexpected name: %q", tag)
	}
	var newer *Release
	if semver.Compare(tag, c.running) > 0 {
		newer = &Release{Version: tag[1:], URL: pageURL + tag}
	}
	c.newer.Store(newer)
	return nil
}

func (c *Checker) latestTag(ctx context.Context) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return "", err
	}
	// GitHub requires a name. It gets the one of the product, without its version.
	request.Header.Set("User-Agent", "soaig")
	response, err := c.http.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered %s", response.Status)
	}
	var release struct {
		TagName string `json:"tag_name"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(&release)
	return release.TagName, err
}

// isFinal tells whether a version is a complete one, such as v1.2.3.
func isFinal(version string) bool {
	return semver.IsValid(version) && semver.Canonical(version) == version && semver.Prerelease(version) == ""
}
