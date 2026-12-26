// Package kubernetes calls the few endpoints of the Kubernetes API that Soaig
// needs, from inside a cluster. The official client would bring dozens of
// modules, and a program larger than the control plane, for a few requests.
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
	// watching has no time limit: its answers last as long as the caller wants.
	watching *http.Client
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
	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}
	return &Client{
		url:       "https://" + server,
		tokenFile: filepath.Join(accountDir, "token"),
		namespace: strings.TrimSpace(string(namespace)),
		http:      &http.Client{Timeout: requestTimeout, Transport: transport},
		watching:  &http.Client{Transport: transport},
	}, nil
}

// call sends a JSON document and decodes the answer. PATCH creates or replaces
// the object (server-side apply).
func (c *Client) call(ctx context.Context, method, path string, body, answer any) error {
	response, err := c.send(ctx, c.http, method, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	received, err := io.ReadAll(io.LimitReader(response.Body, maxAnswerBytes))
	if err != nil {
		return err
	}
	return json.Unmarshal(received, answer)
}

// send returns the answer when it is a success. The caller closes its body.
func (c *Client) send(ctx context.Context, client *http.Client, method, path string, body any) (*http.Response, error) {
	content, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, c.url+path, bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	// Kubernetes renews this file: it is read at each request.
	token, err := os.ReadFile(c.tokenFile)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	request.Header.Set("Content-Type", "application/json")
	if method == http.MethodPatch {
		request.Header.Set("Content-Type", "application/apply-patch+yaml")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < http.StatusMultipleChoices {
		return response, nil
	}
	defer func() { _ = response.Body.Close() }()
	received, err := io.ReadAll(io.LimitReader(response.Body, maxAnswerBytes))
	if err != nil {
		return nil, err
	}
	return nil, &StatusError{Code: response.StatusCode, Message: reason(received)}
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
