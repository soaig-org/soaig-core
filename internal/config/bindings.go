package config

import (
	"slices"
	"strings"
)

// binding is an enabled plugin with its references resolved.
type binding struct {
	entity Entity
	spec   PluginSpec
}

// scopes indexes the bindings of a workspace, so that resolving a route does not
// read the bindings of the others.
type scopes struct {
	global  []binding
	service map[string][]binding
	route   map[string][]binding
}

func (s *scopes) add(b binding) {
	switch {
	case b.spec.Route != "":
		s.route[b.spec.Route] = append(s.route[b.spec.Route], b)
	case b.spec.Service != "":
		s.service[b.spec.Service] = append(s.service[b.spec.Service], b)
	default:
		s.global = append(s.global, b)
	}
}

// resolve keeps the most specific binding of each plugin for a route, once
// without consumer and once per consumer: route, then service, then workspace.
func resolve(in *scopes, service, route string) []SnapshotPlugin {
	if in == nil {
		return nil
	}
	chosen := map[string]*SnapshotPlugin{}
	// From the least to the most specific: the last one wins.
	for _, bindings := range [][]binding{in.global, in.service[service], in.route[route]} {
		for _, b := range bindings {
			p := chosen[b.spec.Plugin]
			if p == nil {
				p = &SnapshotPlugin{Plugin: b.spec.Plugin}
				chosen[b.spec.Plugin] = p
			}
			resolved := SnapshotBinding{ID: b.entity.ID, Config: b.spec.Config}
			if b.spec.Consumer == "" {
				p.Default, p.Priority = &resolved, b.spec.Priority
				continue
			}
			if p.Consumers == nil {
				p.Consumers = map[string]SnapshotBinding{}
			}
			p.Consumers[b.spec.Consumer] = resolved
		}
	}

	plugins := make([]SnapshotPlugin, 0, len(chosen))
	for _, p := range chosen {
		plugins = append(plugins, *p)
	}
	slices.SortFunc(plugins, func(a, b SnapshotPlugin) int { return strings.Compare(a.Plugin, b.Plugin) })
	return plugins
}
