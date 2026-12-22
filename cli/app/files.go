package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/plugins"
)

// read returns the content of a file, or the standard input for "-".
func read(file string, env Env) ([]byte, error) {
	if file == "-" {
		return io.ReadAll(env.Stdin)
	}
	return os.ReadFile(file)
}

func newCatalog(env Env) (*config.Catalog, error) {
	return config.NewCatalog(api.Schemas, plugins.Folders(env.Getenv("SOAIG_PLUGINS_DIR"))...)
}

// parseFile validates a file, whose content is also returned.
func parseFile(catalog *config.Catalog, file string, env Env) (*config.Declaration, []byte, error) {
	content, err := read(file, env)
	if err != nil {
		return nil, nil, err
	}
	declaration, err := catalog.ParseFile(content)
	if err != nil {
		return nil, nil, fmt.Errorf("%s is not valid:\n%w", file, err)
	}
	return declaration, content, nil
}

// compileFiles merges files into the snapshot of a standalone gateway.
func compileFiles(files []string, env Env) (*config.Snapshot, error) {
	catalog, err := newCatalog(env)
	if err != nil {
		return nil, err
	}
	var entities []config.Entity
	for _, file := range files {
		declaration, _, err := parseFile(catalog, file, env)
		if err != nil {
			return nil, err
		}
		for _, kind := range config.Kinds {
			entities = append(entities, declaration.Entities[kind]...)
		}
	}
	// The version only has to change when the files do.
	snapshot, err := catalog.Compile(entities, uint64(time.Now().Unix())) // #nosec G115 -- positive until year 292 billion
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
	snapshot, err := compileFiles(flags.Args(), env)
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
	snapshot, err := compileFiles(flags.Args(), env)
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
	return replaceFile(*output, content)
}

// replaceFile renames the new file at the end, so that a gateway never reads
// half of it.
func replaceFile(name string, content []byte) error {
	temporary := name + ".tmp"
	if err := os.WriteFile(temporary, content, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, name)
}
