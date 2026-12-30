package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/soaig-org/soaig-core/internal/config"
)

// Admin is the Admin API, seen from one workspace.
type Admin struct {
	// URL is its address, without a path.
	URL       string
	Workspace string
	// Token returns the current token: Kubernetes renews it.
	Token func() (string, error)
	HTTP  *http.Client
}

// refusal is an answer of the Admin API that is not a success.
type refusal struct {
	status   int
	message  string
	problems []config.Problem
}

func (r *refusal) Error() string {
	text := fmt.Sprintf("the control plane answered %d: %s", r.status, r.message)
	if len(r.problems) > 0 {
		text += "\n" + (&config.ValidationError{Problems: r.problems}).Error()
	}
	return text
}

// call sends a document to a path of the workspace, and decodes the answer.
func (a *Admin) call(ctx context.Context, method, path string, body, answer any) error {
	content, err := json.Marshal(body)
	if err != nil {
		return err
	}
	address := strings.TrimSuffix(a.URL, "/") + "/v1/workspaces/" + url.PathEscape(a.Workspace) + "/" + path
	request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(content))
	if err != nil {
		return err
	}
	token, err := a.Token()
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := a.HTTP.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	received, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode >= http.StatusMultipleChoices {
		return refused(response.StatusCode, received)
	}
	if answer == nil {
		return nil
	}
	return json.Unmarshal(received, answer)
}

func refused(status int, content []byte) error {
	var body struct {
		Error struct {
			Message  string           `json:"message"`
			Problems []config.Problem `json:"problems"`
		} `json:"error"`
	}
	if json.Unmarshal(content, &body) != nil || body.Error.Message == "" {
		body.Error.Message = "no explanation"
	}
	return &refusal{status, body.Error.Message, body.Error.Problems}
}

// apply gives a document to the workspace, by kind of entity.
func (a *Admin) apply(ctx context.Context, document map[string]any) error {
	document["format"], document["workspace"] = config.FileFormat, a.Workspace
	return a.call(ctx, http.MethodPut, "config", document, nil)
}

// list reads every entity of a collection, by name.
func (a *Admin) list(ctx context.Context, collection string) (map[string]map[string]any, error) {
	all := map[string]map[string]any{}
	for query := "?limit=1000"; ; {
		var page struct {
			Items []map[string]any `json:"items"`
			Next  string           `json:"next"`
		}
		if err := a.call(ctx, http.MethodGet, collection+query, nil, &page); err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			for _, added := range []string{"id", "workspace", "created_at", "updated_at"} {
				delete(item, added)
			}
			name, _ := item["name"].(string)
			all[name] = item
		}
		if page.Next == "" {
			return all, nil
		}
		query = "?limit=1000&after=" + url.QueryEscape(page.Next)
	}
}

// givenCertificate is one that the control plane keeps.
type givenCertificate struct {
	fingerprint string
	// used tells whether it is good for a host of the workspace.
	used bool
}

// certificates returns the ones that the controller gave, by name.
func (a *Admin) certificates(ctx context.Context) (map[string]givenCertificate, error) {
	var found struct {
		Items []struct {
			Name        string   `json:"name"`
			Fingerprint string   `json:"fingerprint"`
			Readable    bool     `json:"readable"`
			Hosts       []string `json:"hosts"`
		} `json:"items"`
	}
	if err := a.call(ctx, http.MethodGet, "certificates", nil, &found); err != nil {
		return nil, err
	}
	given := map[string]givenCertificate{}
	for _, item := range found.Items {
		if !strings.HasPrefix(item.Name, certificatePrefix) {
			continue
		}
		found := givenCertificate{used: len(item.Hosts) > 0}
		if item.Readable { // the others are given again
			found.fingerprint = item.Fingerprint
		}
		given[item.Name] = found
	}
	return given, nil
}

func (a *Admin) putCertificate(ctx context.Context, name string, chain, key []byte) error {
	return a.call(ctx, http.MethodPut, "certificates/"+url.PathEscape(name),
		map[string]string{"certificate": string(chain), "private_key": string(key)}, nil)
}

func (a *Admin) deleteCertificate(ctx context.Context, name string) error {
	return a.call(ctx, http.MethodDelete, "certificates/"+url.PathEscape(name), nil, nil)
}

// problemsOf returns what the control plane does not accept in a document, if it is that.
func problemsOf(err error) []config.Problem {
	var answer *refusal
	if errors.As(err, &answer) && answer.status == http.StatusUnprocessableEntity {
		return answer.problems
	}
	return nil
}
