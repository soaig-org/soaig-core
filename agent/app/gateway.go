package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

const (
	reloadTimeout = 30 * time.Second
	reloadRetry   = 200 * time.Millisecond
	// The control plane reads messages of 4 MiB at most.
	maxStatusBytes = 3 << 20
	maxErrorBytes  = 64 << 10
)

// gateway talks to nginx through a socket private to the container.
type gateway struct{ client *http.Client }

func newGateway(socket string) *gateway {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
	return &gateway{client: &http.Client{Timeout: reloadTimeout, Transport: &http.Transport{DialContext: dial}}}
}

func (g *gateway) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	// The host is not used: every connection goes to the socket.
	request, err := http.NewRequestWithContext(ctx, method, "http://gateway"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return g.client.Do(request)
}

// status reads the state of the gateway. The version is 0 when it does not
// answer or has no configuration, so that the control plane sends one.
func (g *gateway) status(ctx context.Context) (body []byte, version uint64) {
	response, err := g.send(ctx, http.MethodGet, "/status", nil)
	if err != nil {
		return nil, 0
	}
	defer func() { _ = response.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(response.Body, maxStatusBytes))
	if err != nil {
		return nil, 0
	}
	var document struct {
		Snapshot struct {
			Version uint64 `json:"version"`
		} `json:"snapshot"`
	}
	if json.Unmarshal(body, &document) != nil {
		return nil, 0
	}
	return body, document.Snapshot.Version
}

// refusedError is the answer of a gateway that cannot run a snapshot.
type refusedError struct{ message string }

func (e *refusedError) Error() string { return "the gateway refused the snapshot: " + e.message }

// reload asks the gateway to load the new snapshot. The gateway may still be starting:
// it is retried for a while.
func (g *gateway) reload(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	for {
		response, err := g.send(ctx, http.MethodPost, "/reload", nil)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(response.Body, maxErrorBytes))
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
			message := string(bytes.TrimSpace(body))
			if response.StatusCode == http.StatusServiceUnavailable {
				return errors.New("the gateway could not apply the snapshot: " + message)
			}
			return &refusedError{message: message}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the gateway does not answer: %w", err)
		case <-time.After(reloadRetry):
		}
	}
}
