# 0070. Serve the Gateway API of Kubernetes with the controller of the Ingress objects

## Context

The Gateway API is the successor of `Ingress`: a team describes its routes in `HTTPRoute` objects, and the operator of the cluster keeps the `Gateway`. [0068](0068-kubernetes-ingress.md) left it for later. It comes with conformance tests, which say what a controller really does.

## Decision

- The controller of [0068](0068-kubernetes-ingress.md) serves it too, in the same workspace and with the same identity. It is off without `--gateway-controller`, and needs no new dependency.
- The controller serves the classes that carry its `controllerName`, whatever their name.
- A `Gateway` does not create gateways: all of them share the fleet and its address, on the ports named `http` and `https` of its service. Another port, an address or a parameter is refused.
- The controller supports the core of the `HTTPRoute`: hosts, paths, headers, weights, `RequestHeaderModifier` and `RequestRedirect`, with the matching of methods. The rest is refused with the whole route, in its status. Serving a part of a route would do something else than what people wrote.
- What a route asks for beyond the routing is a plugin: `redirect`, `request-transformer`, and `mock` for the 500 of a rule without any backend that works. Their names start with `gateway-api.`, only the controller may write them, and it cannot touch the others: a file of configuration gives this prefix in `plugins_prefix`. When people already run the same plugin on the same route, the route is refused.
- When several routes ask for the same host and path, their `priority` keeps the order of the specification. It is 1 at least: an `HTTPRoute` goes before an `Ingress`.
- An HTTPS listener shows its certificate for all its names, even the ones that no route serves. The control plane only uses a certificate for the hosts that the workspace names, so a disabled route names them, on a path of its own. The control plane refuses the hosts of another workspace there, as in any route.
- Status is written only when it changes. What other controllers wrote in the same object stays.

## Consequences

- Two `Gateway` objects are not isolated from each other: a request reaches the routes of both, whatever the listener. The conformance test `HTTPRouteMultipleGateways` cannot pass, and the conformance of the profile `GATEWAY-HTTP` is partial.
- When one backend of a rule cannot work, the others take its share. The specification asks for a 500 in this proportion.
- A rule with several backends has a service of its own: a plugin that people put on the service of one of these backends does not run there. They put it on the route or on the workspace.
- A headless service whose port only has a name is refused, because the controller does not read the pods.
- The gateways must know the `schemes` of a route and the plugin `redirect`: update them before turning the Gateway API on.
