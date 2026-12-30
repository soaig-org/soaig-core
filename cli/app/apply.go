package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/soaig-org/soaig-core/internal/config"
)

func apply(ctx context.Context, args []string, env Env) error {
	flags := newFlags("apply")
	dryRun := flags.Bool("dry-run", false, "show the changes without applying them")
	if err := parse(flags, args, env, 1, 1); err != nil {
		return err
	}
	file := flags.Arg(0)
	content, err := read(file, env)
	if err != nil {
		return err
	}
	workspace, err := config.WorkspaceOf(content)
	if err != nil {
		return notValid(file, err)
	}
	changes, err := putConfig(ctx, env, workspace, content, *dryRun)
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
	path := "/v1/workspaces/" + url.PathEscape(workspace) + "/config"
	if dryRun {
		path += "?dry_run=true"
	}
	content, err := callAdmin(ctx, env, call{method: http.MethodPut, path: path, contentType: "application/yaml", body: file})
	if err != nil {
		return nil, err
	}
	var result struct {
		Changes []config.Change `json:"changes"`
	}
	err = json.Unmarshal(content, &result)
	return result.Changes, err
}
