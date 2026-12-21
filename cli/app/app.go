// Package app implements the commands of soaigctl.
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/plugins"
)

const usage = `soaigctl manages Soaig.

Usage:
  soaigctl validate FILE...                 check declarative files
  soaigctl compile [--output FILE] FILE...  build the snapshot of a standalone gateway
  soaigctl apply [--dry-run] FILE           bring a workspace to the state of a file
  soaigctl key                              generate an API key and its hash
  soaigctl certs --dir DIR [--host NAME]... [--data-plane NAME]...
                                            issue the certificates of the sync channel
  soaigctl version

FILE is a YAML or JSON file, or - for the standard input.

Environment:
  SOAIG_ADMIN_URL    address of the Admin API (default http://localhost:8001)
  SOAIG_ADMIN_TOKEN  administrator token
  SOAIG_PLUGINS_DIR  folder of additional plugins
`

const requestTimeout = 60 * time.Second

// Env is what a command reads and writes.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
}

// errUsage is returned once the usage has been printed.
var errUsage = errors.New("usage")

// Run executes a command and returns the exit status: 0 on success, 1 on
// failure, 2 when the command line is wrong.
func Run(ctx context.Context, args []string, env Env) int {
	commands := map[string]func(context.Context, []string, Env) error{
		"validate": validate,
		"compile":  compile,
		"apply":    apply,
		"key":      key,
		"certs":    certs,
		"version":  version,
	}
	if len(args) == 0 {
		_, _ = fmt.Fprint(env.Stderr, usage)
		return 2
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = fmt.Fprint(env.Stdout, usage)
		return 0
	}
	command, ok := commands[args[0]]
	if !ok {
		_, _ = fmt.Fprintf(env.Stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	err := command(ctx, args[1:], env)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		return 2
	default:
		_, _ = fmt.Fprintln(env.Stderr, err)
		return 1
	}
}

// parse reads flags, and checks the number of remaining arguments. A negative
// maximum means no limit.
func parse(flags *flag.FlagSet, args []string, env Env, minimum, maximum int) error {
	flags.SetOutput(env.Stderr)
	if err := flags.Parse(args); err != nil {
		return errUsage
	}
	if flags.NArg() < minimum || maximum >= 0 && flags.NArg() > maximum {
		_, _ = fmt.Fprint(env.Stderr, usage)
		return errUsage
	}
	return nil
}

func newFlags(name string) *flag.FlagSet { return flag.NewFlagSet(name, flag.ContinueOnError) }

func version(_ context.Context, args []string, env Env) error {
	if err := parse(newFlags("version"), args, env, 0, 0); err != nil {
		return err
	}
	_, err := fmt.Fprintln(env.Stdout, internal.Version)
	return err
}

func key(_ context.Context, args []string, env Env) error {
	if err := parse(newFlags("key"), args, env, 0, 0); err != nil {
		return err
	}
	value, hash := apikey.Generate()
	_, err := fmt.Fprintf(env.Stdout, "key:    %s\nsha256: %s\n", value, hash)
	return err
}

type names []string

func (n *names) String() string { return strings.Join(*n, ",") }

func (n *names) Set(value string) error {
	*n = append(*n, value)
	return nil
}

func certs(_ context.Context, args []string, env Env) error {
	flags := newFlags("certs")
	dir := flags.String("dir", "", "folder to write to")
	var hosts, dataPlanes names
	flags.Var(&hosts, "host", "name or address of the control plane, repeatable")
	flags.Var(&dataPlanes, "data-plane", "name of a data plane, repeatable")
	if err := parse(flags, args, env, 0, 0); err != nil {
		return err
	}
	if *dir == "" || len(hosts)+len(dataPlanes) == 0 {
		_, _ = fmt.Fprint(env.Stderr, usage)
		return errUsage
	}
	for _, name := range dataPlanes {
		if !config.ValidName(name) {
			return fmt.Errorf("%q is not a valid data plane name", name)
		}
	}
	return pki.Generate(*dir, hosts, dataPlanes)
}

func read(file string, env Env) ([]byte, error) {
	if file == "-" {
		return io.ReadAll(env.Stdin)
	}
	return os.ReadFile(file)
}

func load(files []string, env Env) (*config.Snapshot, error) {
	catalog, err := config.NewCatalog(api.Schemas, plugins.Folders(env.Getenv("SOAIG_PLUGINS_DIR"))...)
	if err != nil {
		return nil, err
	}
	var entities []config.Entity
	for _, file := range files {
		content, err := read(file, env)
		if err != nil {
			return nil, err
		}
		declaration, err := catalog.ParseFile(content)
		if err != nil {
			return nil, fmt.Errorf("%s is not valid:\n%w", file, err)
		}
		for _, kind := range config.Kinds {
			entities = append(entities, declaration.Entities[kind]...)
		}
	}
	// The version only has to change when the files do.
	snapshot, err := config.Compile(entities, uint64(time.Now().Unix())) // #nosec G115 -- positive until year 292 billion
	if err != nil {
		return nil, fmt.Errorf("the configuration is not valid:\n%w", err)
	}
	return snapshot, nil
}

func validate(_ context.Context, args []string, env Env) error {
	flags := newFlags("validate")
	if err := parse(flags, args, env, 1, -1); err != nil {
		return err
	}
	snapshot, err := load(flags.Args(), env)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(env.Stdout, "valid: %d services, %d routes, %d consumers\n",
		len(snapshot.Services), len(snapshot.Routes), len(snapshot.Consumers))
	return err
}

func compile(_ context.Context, args []string, env Env) error {
	flags := newFlags("compile")
	output := flags.String("output", "-", "file to write, - for the standard output")
	if err := parse(flags, args, env, 1, -1); err != nil {
		return err
	}
	snapshot, err := load(flags.Args(), env)
	if err != nil {
		return err
	}
	content, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if *output == "-" {
		_, err = env.Stdout.Write(append(content, '\n'))
		return err
	}
	// Renamed at the end, so that a gateway never reads half of it.
	temporary := *output + ".tmp"
	if err := os.WriteFile(temporary, content, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, *output)
}

func apply(ctx context.Context, args []string, env Env) error {
	flags := newFlags("apply")
	dryRun := flags.Bool("dry-run", false, "show the changes without applying them")
	if err := parse(flags, args, env, 1, 1); err != nil {
		return err
	}
	content, err := read(flags.Arg(0), env)
	if err != nil {
		return err
	}
	catalog, err := config.NewCatalog(api.Schemas, plugins.Folders(env.Getenv("SOAIG_PLUGINS_DIR"))...)
	if err != nil {
		return err
	}
	declaration, err := catalog.ParseFile(content)
	if err != nil {
		return fmt.Errorf("%s is not valid:\n%w", flags.Arg(0), err)
	}

	var result struct {
		Changes []config.Change `json:"changes"`
	}
	path := "/v1/workspaces/" + url.PathEscape(declaration.Workspace) + "/config"
	if *dryRun {
		path += "?dry_run=true"
	}
	if err := call(ctx, env, http.MethodPut, path, content, &result); err != nil {
		return err
	}
	for _, change := range result.Changes {
		if _, err := fmt.Fprintf(env.Stdout, "%s %s/%s\n", change.Action, change.Kind, change.Name); err != nil {
			return err
		}
	}
	summary := "%d changes applied\n"
	if *dryRun {
		summary = "%d changes to apply\n"
	}
	_, err = fmt.Fprintf(env.Stdout, summary, len(result.Changes))
	return err
}

// call sends a request to the Admin API and decodes its answer.
func call(ctx context.Context, env Env, method, path string, body []byte, result any) error {
	base := env.Getenv("SOAIG_ADMIN_URL")
	if base == "" {
		base = "http://localhost:8001"
	}
	token := env.Getenv("SOAIG_ADMIN_TOKEN")
	if token == "" {
		return errors.New("SOAIG_ADMIN_TOKEN is not set")
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(base, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/yaml")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode == http.StatusOK {
		return json.Unmarshal(content, result)
	}

	var failure struct {
		Error struct {
			Message  string           `json:"message"`
			Problems []config.Problem `json:"problems"`
		} `json:"error"`
	}
	if json.Unmarshal(content, &failure) != nil || failure.Error.Message == "" {
		return fmt.Errorf("the control plane answered %s", response.Status)
	}
	if len(failure.Error.Problems) > 0 {
		return fmt.Errorf("%s\n%w", failure.Error.Message, &config.ValidationError{Problems: failure.Error.Problems})
	}
	return errors.New(failure.Error.Message)
}
