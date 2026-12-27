# 0068. Serve the Ingress objects of Kubernetes with a controller apart

## Context

In a Kubernetes cluster, a team publishes its API with an `Ingress`, a standard object, and expects the gateway to follow. Soaig only knew its own configuration. An `Ingress` also needs exact paths, which the router did not have, and brings private keys, which the Admin API refuses in clear.

## Decision

- A controller, `soaigctl ingress`, reads the cluster and writes through the Admin API. The control plane and the gateways do not know Kubernetes objects, and those who do not use it pay nothing. It is off by default in the Helm chart, and runs from the image of the gateway.
- It fills one workspace, whose services and routes it owns. The Admin API refuses the other writers, whose work would be undone a minute later. The plugins, the consumers and the keys stay to people.
- Everything is compared each time: the controller keeps no state, and any two of them would write the same thing. It follows the objects, and checks again every minute what it does not follow, such as the secrets.
- It keeps the client of Kubernetes of this repository. The official one makes a program larger than the whole control plane.
- The name of a route comes from its address, never from its position in the object: a plugin cannot move to another API. A service or a route that has plugins is disabled instead of removed. An API must never come back without its protection.
- A path whose service cannot be used is a disabled service. Its requests do not fall to a shorter path. A service of the type `ExternalName` is refused: it would let any team reach any host from the gateways.
- What Soaig does not understand becomes an event on the object. There is no annotation: the plugins do the same work, with a schema.
- The gateways call the address of the Kubernetes service, not its pods. Kubernetes balances the connections.
- The control plane recognizes the controller by the token of its pod, as in [0007](0007-pods-identified-by-kubernetes.md). `SOAIG_KUBERNETES_WORKSPACES` gives it one workspace, with its certificates, and nothing else. Kubernetes is only asked about the tokens that name one of these accounts, and an address that sends five wrong ones waits for a minute. A controller that the control plane sees at the same address waits too: its changes come later, and the gateways keep serving.
- `SOAIG_ADMIN_TLS_LISTEN` opens a second port of the Admin API, in HTTPS, with the certificate that the gateways already check. It is not a certificate for browsers.
- A route has a `path_type`, `prefix` or `exact`. An exact path goes before every prefix, whatever their priority, as Kubernetes asks.
- A workspace without a list of hosts accepts certificates for the hosts that its routes name. This changes [0052](0052-certificates-of-workspaces.md), which asked for a list: the hosts of an `Ingress` are not known in advance.

## Consequences

- Whoever can write an `Ingress` can ask for any host that the workspace may serve. The oldest object keeps a path, but a longer path of another team goes first, as with other controllers. A list of hosts on the workspace, or an admission rule of the cluster, sets the limits.
- The controller may read any secret of the cluster whose name it knows. It only reads the ones that an `Ingress` names, in the namespace of this object.
- A wildcard serves every level below it, more than Kubernetes asks.
- An older gateway ignores `path_type` and reads an exact path as a prefix: update the gateways first.
- The Gateway API came later, with the same controller, workspace and identity: see [0070](0070-kubernetes-gateway-api.md).
