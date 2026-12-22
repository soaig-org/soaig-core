package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// fieldManager owns the fields that Soaig writes.
const fieldManager = "soaigctl"

type metadata struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

type secret struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   metadata          `json:"metadata"`
	Data       map[string][]byte `json:"data"`
}

type configMap struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   metadata          `json:"metadata"`
	Data       map[string]string `json:"data"`
}

func describe(name string) metadata {
	return metadata{Name: name, Labels: map[string]string{"app.kubernetes.io/managed-by": fieldManager}}
}

func newSecret(name string, files map[string][]byte) secret {
	return secret{APIVersion: "v1", Kind: "Secret", Metadata: describe(name), Data: files}
}

func (c *Client) collection(kind string) string {
	return "/api/v1/namespaces/" + url.PathEscape(c.namespace) + "/" + kind
}

// Secret returns the files of a secret of the namespace, nil if there is none.
func (c *Client) Secret(ctx context.Context, name string) (map[string][]byte, error) {
	var found secret
	err := c.call(ctx, http.MethodGet, c.collection("secrets")+"/"+url.PathEscape(name), nil, &found)
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return nil, nil
	}
	return found.Data, err
}

// CreateSecret fails when the secret exists.
func (c *Client) CreateSecret(ctx context.Context, name string, files map[string][]byte) error {
	return c.call(ctx, http.MethodPost, c.collection("secrets"), newSecret(name, files), &secret{})
}

// ApplySecret creates or replaces a secret.
func (c *Client) ApplySecret(ctx context.Context, name string, files map[string][]byte) error {
	return c.apply(ctx, "secrets", name, newSecret(name, files))
}

// ApplyConfigMap creates or replaces a ConfigMap.
func (c *Client) ApplyConfigMap(ctx context.Context, name string, files map[string]string) error {
	return c.apply(ctx, "configmaps", name, configMap{APIVersion: "v1", Kind: "ConfigMap", Metadata: describe(name), Data: files})
}

func (c *Client) apply(ctx context.Context, kind, name string, object any) error {
	path := c.collection(kind) + "/" + url.PathEscape(name) + "?force=true&fieldManager=" + fieldManager
	return c.call(ctx, http.MethodPatch, path, object, &struct{}{})
}
