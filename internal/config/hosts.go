package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// HostLimits lists the hosts that each workspace serves. A workspace that is absent, or whose list is nil, has no limit. An empty list allows no host.
type HostLimits map[string][]string

// ValidateHosts checks the hosts of a limit: a route must be able to name each one.
func (c *Catalog) ValidateHosts(hosts []string) error {
	if len(hosts) == 0 {
		return nil
	}
	route, _ := json.Marshal(RouteSpec{Name: "limit", Service: "limit", Hosts: hosts}) // strings only
	_, _, err := c.Normalize(KindRoute, route)
	var invalid *ValidationError
	if errors.As(err, &invalid) {
		for i := range invalid.Problems {
			invalid.Problems[i].Entity = ""
		}
	}
	return err
}

// Check refuses the routes that could take the traffic of another workspace. A
// workspace with a list serves these hosts only, and the hosts of a list are
// closed to the workspaces that do not list them. A route without host takes the
// list, see Complete, so it needs one that is not empty. The error is a
// *ValidationError.
func (l HostLimits) Check(entities []Entity) error {
	owners := l.owners()
	var problems []Problem
	for _, e := range entities {
		if e.Kind != KindRoute {
			continue
		}
		var route RouteSpec
		if err := json.Unmarshal(e.Spec, &route); err != nil {
			return err
		}
		if limit := l[e.Workspace]; limit != nil && len(limit) == 0 && len(route.Hosts) == 0 {
			problems = append(problems, Problem{e.ref(), "hosts", fmt.Sprintf(
				"an administrator gave no host to the workspace %q", e.Workspace)})
		}
		for i, host := range route.Hosts {
			if reason := l.refuse(owners, e.Workspace, host); reason != "" {
				problems = append(problems, Problem{e.ref(), fmt.Sprintf("hosts.%d", i), reason})
			}
		}
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}

// Complete gives the hosts of its workspace to each route that names none, so that
// the gateways only know routes with their final hosts.
func (l HostLimits) Complete(s *Snapshot) {
	for i, route := range s.Routes {
		if len(route.Hosts) == 0 {
			s.Routes[i].Hosts = l[route.Workspace]
		}
	}
}

// FollowsHosts tells whether a route of the workspace names no host: what it
// serves then changes with the hosts of the workspace.
func FollowsHosts(entities []Entity, workspace string) bool {
	return slices.ContainsFunc(entities, func(e Entity) bool {
		var route RouteSpec
		return e.Kind == KindRoute && e.Workspace == workspace && json.Unmarshal(e.Spec, &route) == nil && len(route.Hosts) == 0
	})
}

// owners returns the workspaces that list each host.
func (l HostLimits) owners() map[string]map[string]bool {
	owners := map[string]map[string]bool{}
	for workspace, hosts := range l {
		for _, host := range hosts {
			if owners[host] == nil {
				owners[host] = map[string]bool{}
			}
			owners[host][workspace] = true
		}
	}
	return owners
}

// refuse says why a workspace may not serve a host, without naming the others: the
// author of the route may have no right to know them.
func (l HostLimits) refuse(owners map[string]map[string]bool, workspace, host string) string {
	reserved := false
	for _, listed := range covering(host) {
		if owners[listed][workspace] {
			return ""
		}
		reserved = reserved || len(owners[listed]) > 0
	}
	switch {
	case l[workspace] != nil:
		return fmt.Sprintf("the workspace %q may not serve %s", workspace, host)
	case reserved:
		return fmt.Sprintf("the workspace %q may not serve %s, which is reserved", workspace, host)
	}
	return ""
}

// covering returns what a list may hold to include a host: the host itself, and
// the wildcards above it, as the router of the gateway reads them.
func covering(host string) []string {
	entries := []string{host}
	name := strings.TrimPrefix(host, "*.")
	for {
		_, parent, found := strings.Cut(name, ".")
		if !found {
			return entries
		}
		entries = append(entries, "*."+parent)
		name = parent
	}
}
