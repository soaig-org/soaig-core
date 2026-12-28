package ingress

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

// features are the parts of the Gateway API that Soaig supports, in alphabetical order.
var features = []kubernetes.Feature{
	{Name: "Gateway"}, {Name: "HTTPRoute"}, {Name: "HTTPRouteMethodMatching"}, {Name: "HTTPRoutePortRedirect"},
	{Name: "HTTPRouteSchemeRedirect"}, {Name: "ReferenceGrant"},
}

// tell writes in each object of the Gateway API what became of it, when that changed.
func (c *Controller) tell(ctx context.Context, seen *view, published *kubernetes.Service) {
	for _, class := range seen.classes {
		told := conditionsOf(class.Generation, map[string]problem{accepted: classProblem(class)}, class.Status.Conditions)
		status := kubernetes.GatewayClassStatus{Conditions: told, SupportedFeatures: features}
		if !holds(class.Status.Conditions, told) || !slices.Equal(features, class.Status.SupportedFeatures) {
			c.report(class.Meta, "GatewayClass", c.Kubernetes.WriteGatewayClassStatus(ctx, class.Meta, status))
		}
	}
	for _, g := range seen.gateways {
		if status, changed := c.gatewayStatus(g, published); changed {
			c.report(g.Meta, "Gateway", c.Kubernetes.WriteGatewayStatus(ctx, g.Meta, status))
		}
	}
	for _, r := range seen.routes {
		if status := c.routeStatus(r); !reflect.DeepEqual(status, r.Status) {
			c.report(r.Meta, "HTTPRoute", c.Kubernetes.WriteHTTPRouteStatus(ctx, r.Meta, status))
		}
	}
}

func (c *Controller) report(object kubernetes.Meta, kind string, err error) {
	// The new version of the object is on its way: it is told then.
	if err != nil && !kubernetes.IsConflict(err) {
		c.Logger.Warn("cannot write a status", "kind", kind, "object", object.Key(), "error", err)
	}
}

func (c *Controller) gatewayStatus(g *gateway, published *kubernetes.Service) (kubernetes.GatewayStatus, bool) {
	status := kubernetes.GatewayStatus{Addresses: gatewayAddresses(published), Listeners: []kubernetes.ListenerStatus{}}
	isAccepted, isProgrammed := g.refused, problem{}
	for _, l := range g.listeners {
		told := c.listenerStatus(g, l)
		status.Listeners = append(status.Listeners, told)
		if l.refused.exists() && !isAccepted.exists() {
			isAccepted = because("ListenersNotValid", "The listener %s cannot be used: %s", l.Name, l.refused.message)
		}
	}
	if g.refused.exists() {
		isProgrammed = problem{"Invalid", g.refused.message}
	} else if len(status.Addresses) == 0 {
		isProgrammed = because("AddressNotAssigned", "The service of the gateways has no address yet.")
	}
	status.Conditions = conditionsOf(g.Generation, map[string]problem{accepted: isAccepted, programmed: isProgrammed}, g.Status.Conditions)
	if !g.refused.exists() { // some listeners work
		status.Conditions[0].Status = "True"
	}
	return status, !slices.Equal(status.Addresses, g.Status.Addresses) || !holds(g.Status.Conditions, status.Conditions) ||
		!slices.EqualFunc(status.Listeners, g.Status.Listeners, sameListener)
}

func gatewayAddresses(published *kubernetes.Service) []kubernetes.GatewayAddress {
	addresses := []kubernetes.GatewayAddress{}
	if published == nil {
		return addresses
	}
	for _, found := range addressesOf(published) {
		if found.IP != "" && found.IP != "None" {
			addresses = append(addresses, kubernetes.GatewayAddress{Type: "IPAddress", Value: found.IP})
		} else if found.Hostname != "" {
			addresses = append(addresses, kubernetes.GatewayAddress{Type: "Hostname", Value: found.Hostname})
		}
	}
	return addresses
}

func (c *Controller) listenerStatus(g *gateway, l *listener) kubernetes.ListenerStatus {
	unresolved, unused := l.unresolved, problem{}
	for _, source := range l.secrets {
		if reason := c.outcome.refused[source]; reason != "" {
			unused = because("Invalid", "The certificate of the secret %s is not used: %s.", source.name, reason)
		}
		if reason := c.outcome.unusable[source]; reason != "" {
			unresolved = because("InvalidCertificateRef", "The secret %s cannot be used: %s.", source.name, reason)
		}
	}
	isProgrammed := l.refused
	if !isProgrammed.exists() && unresolved.exists() {
		isProgrammed = because("Invalid", "%s", unresolved.message)
	} else if !isProgrammed.exists() {
		isProgrammed = unused
	}
	var before []kubernetes.Condition
	if at := slices.IndexFunc(g.Status.Listeners, func(s kubernetes.ListenerStatus) bool { return s.Name == l.Name }); at >= 0 {
		before = g.Status.Listeners[at].Conditions
	}
	kinds := l.kinds
	if kinds == nil {
		kinds = []kubernetes.RouteKind{}
	}
	return kubernetes.ListenerStatus{
		Name: l.Name, SupportedKinds: kinds, AttachedRoutes: l.attached,
		Conditions: conditionsOf(g.Generation, map[string]problem{
			accepted: l.refused, programmed: isProgrammed, resolvedRefs: unresolved, conflicted: {},
		}, before),
	}
}

func sameListener(told, before kubernetes.ListenerStatus) bool {
	return told.Name == before.Name && told.AttachedRoutes == before.AttachedRoutes &&
		reflect.DeepEqual(told.SupportedKinds, before.SupportedKinds) && holds(before.Conditions, told.Conditions)
}

// routeStatus replaces what this controller said of a route, and keeps what the others say.
func (c *Controller) routeStatus(r *httpRoute) kubernetes.HTTPRouteStatus {
	var status kubernetes.HTTPRouteStatus
	var before []kubernetes.RouteParentStatus
	for _, found := range r.Status.Parents {
		if found.ControllerName == c.GatewayController {
			before = append(before, found)
		} else {
			status.Parents = append(status.Parents, found)
		}
	}
	refused := problem{}
	if reasons := c.outcome.warnings[ownerOf("HTTPRoute", r.Meta)]; len(reasons) > 0 {
		refused = problem{"UnsupportedValue", strings.Join(slices.Sorted(slices.Values(reasons)), " ")}
	}
	for _, p := range r.parents {
		if !p.refused.exists() {
			p.refused = refused
		}
		var former []kubernetes.Condition
		for _, old := range before {
			if reflect.DeepEqual(old.ParentRef, p.ref) {
				former = old.Conditions
			}
		}
		status.Parents = append(status.Parents, kubernetes.RouteParentStatus{
			ParentRef: p.ref, ControllerName: c.GatewayController,
			Conditions: conditionsOf(r.Generation, map[string]problem{accepted: p.refused, resolvedRefs: r.unresolved}, former),
		})
	}
	return status
}

// conditionsOf writes conditions, sorted by type. The date of one that says the same thing as
// before does not change.
func conditionsOf(generation int64, facts map[string]problem, before []kubernetes.Condition) []kubernetes.Condition {
	var told []kubernetes.Condition
	for kind, p := range facts {
		condition := kubernetes.Condition{
			Type: kind, Status: "True", Reason: kind, ObservedGeneration: generation,
			LastTransitionTime: time.Now().UTC().Format(time.RFC3339),
		}
		if p.exists() != (kind == conflicted) {
			condition.Status = "False"
		}
		if p.exists() {
			condition.Reason, condition.Message = p.reason, p.message
		} else if kind == conflicted {
			condition.Reason = "NoConflicts"
		}
		for _, old := range before {
			if old.Type == kind && old.Status == condition.Status {
				condition.LastTransitionTime = old.LastTransitionTime
			}
		}
		told = append(told, condition)
	}
	slices.SortFunc(told, func(a, b kubernetes.Condition) int { return cmp.Compare(a.Type, b.Type) })
	return told
}

// holds tells whether a status already has these conditions. Other programs may add theirs.
func holds(before, told []kubernetes.Condition) bool {
	return !slices.ContainsFunc(told, func(c kubernetes.Condition) bool { return !slices.Contains(before, c) })
}
