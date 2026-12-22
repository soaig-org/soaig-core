// Package kubernetes calls the few endpoints of the Kubernetes API that Soaig
// needs, from inside a cluster. The official client would bring dozens of
// modules for three requests.
package kubernetes

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AccountDir is where Kubernetes mounts the account of a pod.
const AccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

const (
	requestTimeout = 10 * time.Second
	maxAnswerBytes = 4 << 20
)

// Client talks to the API server of the cluster with the account of the pod.
type Client struct {
	url       string
	tokenFile string
	namespace string
	http      *http.Client
}

// StatusError is an answer of the API server that is not a success.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("the Kubernetes API answered %d: %s", e.Code, e.Message)
}

// Server returns the address of the API server, that Kubernetes writes in the
// environment of each pod.
func Server(getenv func(string) string) string {
	return net.JoinHostPort(getenv("KUBERNETES_SERVICE_HOST"), getenv("KUBERNETES_SERVICE_PORT"))
}

// InCluster returns a client of the API server, with the account of the pod.
func InCluster(server, accountDir string) (*Client, error) {
	authority, err := os.ReadFile(filepath.Join(accountDir, "ca.crt"))
	if err != nil {
		return nil, fmt.Errorf("reading the account of the pod, outside a cluster there is none: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(authority) {
		return nil, errors.New("no certificate in the ca.crt of the pod account")
	}
	namespace, err := os.ReadFile(filepath.Join(accountDir, "namespace"))
	if err != nil {
		return nil, fmt.Errorf("reading the account of the pod: %w", err)
	}
	return &Client{
		url:       "https://" + server,
		tokenFile: filepath.Join(accountDir, "token"),
		namespace: strings.TrimSpace(string(namespace)),
		http: &http.Client{
			Timeout:   requestTimeout,
			Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}},
		},
	}, nil
}

// call sends a JSON document and decodes the answer. PATCH creates or replaces
// the object (server-side apply).
func (c *Client) call(ctx context.Context, method, path string, body, answer any) error {
	content, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, method, c.url+path, bytes.NewReader(content))
	if err != nil {
		return err
	}
	// Kubernetes renews this file: it is read at each request.
	token, err := os.ReadFile(c.tokenFile)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	request.Header.Set("Content-Type", "application/json")
	if method == http.MethodPatch {
		request.Header.Set("Content-Type", "application/apply-patch+yaml")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	received, err := io.ReadAll(io.LimitReader(response.Body, maxAnswerBytes))
	if err != nil {
		return err
	}
	if response.StatusCode >= http.StatusMultipleChoices {
		return &StatusError{Code: response.StatusCode, Message: reason(received)}
	}
	return json.Unmarshal(received, answer)
}

// reason extracts the message of a Kubernetes Status document.
func reason(body []byte) string {
	var status struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &status) != nil || status.Message == "" {
		return "no explanation"
	}
	return status.Message
}
