package app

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
	"time"

	"github.com/soaig-org/soaig-core/internal/config"
)

const requestTimeout = 60 * time.Second

func apply(ctx context.Context, args []string, env Env) error {
	flags := newFlags("apply")
	dryRun := flags.Bool("dry-run", false, "show the changes without applying them")
	if err := parse(flags, args, env, 1, 1); err != nil {
		return err
	}
	catalog, err := newCatalog(env)
	if err != nil {
		return err
	}
	declaration, content, err := parseFile(catalog, flags.Arg(0), env)
	if err != nil {
		return err
	}
	changes, err := putConfig(ctx, env, declaration.Workspace, content, *dryRun)
	if err != nil {
		return err
	}
	return printChanges(env.Stdout, changes, *dryRun)
}

func printChanges(w io.Writer, changes []config.Change, dryRun bool) error {
	for _, change := range changes {
		if _, err := fmt.Fprintf(w, "%s %s/%s\n", change.Action, change.Kind, change.Name); err != nil {
			return err
		}
	}
	summary := "%d changes applied\n"
	if dryRun {
		summary = "%d changes to apply\n"
	}
	_, err := fmt.Fprintf(w, summary, len(changes))
	return err
}

// putConfig sends a file to the Admin API, and returns what it changes.
func putConfig(ctx context.Context, env Env, workspace string, file []byte, dryRun bool) ([]config.Change, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	request, err := newConfigRequest(ctx, env, workspace, file, dryRun)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, failure(response.Status, content)
	}
	var result struct {
		Changes []config.Change `json:"changes"`
	}
	err = json.Unmarshal(content, &result)
	return result.Changes, err
}

func newConfigRequest(ctx context.Context, env Env, workspace string, file []byte, dryRun bool) (*http.Request, error) {
	base := env.Getenv("SOAIG_ADMIN_URL")
	if base == "" {
		base = "http://localhost:8001"
	}
	token := env.Getenv("SOAIG_ADMIN_TOKEN")
	if token == "" {
		return nil, errors.New("SOAIG_ADMIN_TOKEN is not set")
	}
	address := strings.TrimSuffix(base, "/") + "/v1/workspaces/" + url.PathEscape(workspace) + "/config"
	if dryRun {
		address += "?dry_run=true"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, address, bytes.NewReader(file))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/yaml")
	return request, nil
}

// failure turns an error answer of the Admin API into an error.
func failure(status string, content []byte) error {
	var body struct {
		Error struct {
			Message  string           `json:"message"`
			Problems []config.Problem `json:"problems"`
		} `json:"error"`
	}
	if json.Unmarshal(content, &body) != nil || body.Error.Message == "" {
		return fmt.Errorf("the control plane answered %s", status)
	}
	if len(body.Error.Problems) > 0 {
		return fmt.Errorf("%s\n%w", body.Error.Message, &config.ValidationError{Problems: body.Error.Problems})
	}
	return errors.New(body.Error.Message)
}
