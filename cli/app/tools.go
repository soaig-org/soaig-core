package app

import (
	"context"
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/openapi"
)

// tools prints the mcp plugin of a service, to put in its declarative file.
func tools(_ context.Context, args []string, env Env) error {
	flags := newFlags("tools")
	if err := parse(flags, args, env, 2, 2); err != nil {
		return err
	}
	service, file := flags.Arg(0), flags.Arg(1)
	if !config.ValidName(service) {
		return fmt.Errorf("%q is not the name of a service", service)
	}
	content, err := read(file, env)
	if err != nil {
		return err
	}
	result, err := openapi.Convert(content)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	for _, s := range result.Skipped {
		_, _ = fmt.Fprintf(env.Stderr, "skipped %s %s: %s\n", s.Method, s.Path, s.Reason)
	}
	return printPlugin(env, service, result)
}

func printPlugin(env Env, service string, result *openapi.Result) error {
	type settings struct {
		BasePath string         `yaml:"base_path"`
		Tools    []openapi.Tool `yaml:"tools"`
	}
	type plugin struct {
		Name    string   `yaml:"name"`
		Plugin  string   `yaml:"plugin"`
		Service string   `yaml:"service"`
		Config  settings `yaml:"config"`
	}
	encoder := yaml.NewEncoder(env.Stdout)
	encoder.SetIndent(2)
	return encoder.Encode(map[string][]plugin{"plugins": {
		{Name: service + "-mcp", Plugin: "mcp", Service: service, Config: settings{result.BasePath, result.Tools}},
	}})
}
