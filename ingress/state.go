package ingress

import (
	"context"
	"maps"
	"slices"
	"strings"
)

// state is what the workspace holds now.
type state struct {
	upstreams, services, routes map[string]map[string]any
	// ownPlugins tells whether the workspace has plugins of the controller.
	ownPlugins bool
	// used gives the name of the plugin of people, by route and kind of plugin.
	used map[[2]string]string
	// kept are the services and the routes to disable instead of removing them.
	kept struct{ services, routes map[string]bool }
	all  bool
}

func (c *Controller) read(ctx context.Context) (*state, error) {
	lists := map[string]map[string]map[string]any{}
	for _, collection := range []string{"upstreams", "services", "routes", "plugins"} {
		found, err := c.Admin.list(ctx, collection)
		if err != nil {
			return nil, err
		}
		lists[collection] = found
	}
	s := &state{upstreams: lists["upstreams"], services: lists["services"], routes: lists["routes"], used: map[[2]string]string{}}
	s.kept.services, s.kept.routes = map[string]bool{}, map[string]bool{}
	for name, plugin := range lists["plugins"] {
		if strings.HasPrefix(name, pluginPrefix) {
			s.ownPlugins = true
			continue
		}
		s.keep(name, plugin)
	}
	return s, nil
}

// keep remembers a plugin of people, and what it protects.
func (s *state) keep(name string, plugin map[string]any) {
	if service, _ := plugin["service"].(string); service != "" {
		s.kept.services[service] = true
	}
	route, _ := plugin["route"].(string)
	if route == "" {
		return
	}
	s.kept.routes[route] = true
	if kind, _ := plugin["plugin"].(string); plugin["enabled"] != false {
		s.used[[2]string{route, kind}] = name
	}
}

// dropConflicts removes the routes whose own plugin would run beside the same one of people:
// the control plane would refuse everything.
func (s *state) dropConflicts(wanted *plan) {
	for _, name := range slices.Sorted(maps.Keys(wanted.plugins)) {
		own, planned := wanted.plugins[name]
		if other := s.used[[2]string{own.Route, own.Plugin}]; planned && other != "" {
			wanted.drop(own.Route, "its filter needs the plugin "+own.Plugin+", that "+other+" already runs on the route "+own.Route)
		}
	}
}

// keepAll disables everything instead of removing it, for what this controller does not
// understand. It tells whether that is new.
func (s *state) keepAll() bool {
	before := s.all
	s.all = true
	return !before
}

// merge returns the document of the plan, with what has plugins and is not in the cluster any
// more. That is disabled, not removed: when it comes back, it is protected as before.
func (s *state) merge(wanted *plan) map[string]any {
	neededServices, neededUpstreams := maps.Clone(s.kept.services), map[string]bool{}
	routes := sorted(wanted.routes)
	for _, former := range unplanned(s.routes, wanted.routes, s.kept.routes, s.all) {
		routes = append(routes, disabled(former))
		service, _ := former["service"].(string)
		neededServices[service] = true
	}
	services := sorted(wanted.services)
	for _, former := range unplanned(s.services, wanted.services, neededServices, s.all) {
		services = append(services, disabled(former))
		upstream, _ := former["upstream"].(string)
		neededUpstreams[upstream] = true
	}
	document := map[string]any{"services": services, "routes": routes}
	// Only when they are needed: an older control plane does not let the controller write them.
	if len(wanted.upstreams)+len(s.upstreams) > 0 {
		upstreams := sorted(wanted.upstreams)
		for _, former := range unplanned(s.upstreams, wanted.upstreams, neededUpstreams, false) {
			upstreams = append(upstreams, former)
		}
		document["upstreams"] = upstreams
	}
	if plugins := sorted(wanted.plugins); len(plugins) > 0 || s.ownPlugins {
		document["plugins"], document["plugins_prefix"] = plugins, pluginPrefix
	}
	return document
}

// unplanned returns the entities of the workspace that the plan does not have and that must
// stay: the needed ones, or all of them.
func unplanned[T any](current map[string]map[string]any, planned map[string]T, needed map[string]bool, all bool) []map[string]any {
	var found []map[string]any
	for _, name := range slices.Sorted(maps.Keys(current)) {
		if _, exists := planned[name]; !exists && (all || needed[name]) {
			found = append(found, current[name])
		}
	}
	return found
}

// sorted returns the values by name, so that two documents compare well.
func sorted[T any](entities map[string]T) []any {
	values := []any{}
	for _, name := range slices.Sorted(maps.Keys(entities)) {
		values = append(values, entities[name])
	}
	return values
}

func disabled(document map[string]any) map[string]any {
	copied := maps.Clone(document)
	copied["enabled"] = false
	return copied
}
