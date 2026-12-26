package config

import (
	"encoding/json"
	"fmt"
	"slices"
)

// PluginLimits lists the plugins that each workspace may configure. A workspace
// that is absent, or whose list is nil, has no limit. An empty list allows none.
type PluginLimits map[string][]string

// ValidatePlugins checks the plugins of a limit: each one must exist, and appear once.
func (c *Catalog) ValidatePlugins(names []string) error {
	var problems []Problem
	for i, name := range names {
		path := fmt.Sprintf("plugins.%d", i)
		if _, ok := c.plugins[name]; !ok {
			problems = append(problems, Problem{Path: path, Message: fmt.Sprintf("unknown plugin %q", name)})
		} else if slices.Contains(names[:i], name) {
			problems = append(problems, Problem{Path: path, Message: fmt.Sprintf("%s is already in the list", name)})
		}
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}

// Check refuses the plugins that their workspace may not configure, even disabled:
// an editor could enable them. The error is a *ValidationError.
func (l PluginLimits) Check(entities []Entity) error {
	return refusePlugins(entities, func(workspace, plugin string) bool {
		allowed := l[workspace]
		return allowed == nil || slices.Contains(allowed, plugin)
	})
}

// UploadLimits lists the workspaces that may configure each plugin that was sent as a
// file. A plugin that is absent, or whose list is nil, has no limit.
type UploadLimits map[string][]string

// Check refuses these plugins in the other workspaces, even disabled. The error is a
// *ValidationError.
func (l UploadLimits) Check(entities []Entity) error {
	return refusePlugins(entities, func(workspace, plugin string) bool {
		allowed := l[plugin]
		return allowed == nil || slices.Contains(allowed, workspace)
	})
}

func refusePlugins(entities []Entity, mayUse func(workspace, plugin string) bool) error {
	var problems []Problem
	for _, e := range entities {
		if e.Kind != KindPlugin {
			continue
		}
		var binding struct {
			Plugin string `json:"plugin"`
		}
		if err := json.Unmarshal(e.Spec, &binding); err != nil {
			return err
		}
		if !mayUse(e.Workspace, binding.Plugin) {
			problems = append(problems, Problem{e.ref(), "plugin",
				fmt.Sprintf("the workspace %q may not use the plugin %s", e.Workspace, binding.Plugin)})
		}
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}
