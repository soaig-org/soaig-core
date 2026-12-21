# 0007. Let Kubernetes identify the gateways that run in it

## Context

A gateway proves who it is with a client certificate, and its common name is its identity (see [0002](0002-agent-and-snapshots.md)). In a Deployment, every pod mounts the same files: they would all have the same name, and autoscaling creates pods that nobody can issue a certificate for in advance.

## Decision

In a cluster, the agent presents the token that Kubernetes gives to its pod, issued for the audience `soaig-control-plane`. The control plane has it checked by the TokenReview API, accepts only the service accounts of its settings, and names the gateway `<namespace>.<pod>` from the answer of Kubernetes. The channel is still TLS, and the gateway still verifies the control plane and the signature of each snapshot.

A gateway outside the cluster keeps its certificate, on the same control plane. When both are present, the certificate wins.

The control plane does not exchange the token for a certificate. It would need the key of the authority at all times, to obtain what the token already gives.

Pods never come back under the same name: a pod that reported nothing for an hour leaves the list of gateways.

`soaigctl kubernetes-certs`, run by the Helm chart, keeps the authority in a secret and renews the certificate of the control plane.

## Consequences

- A new pod joins without any manual step.
- When the Kubernetes API does not answer, a pod cannot connect. Those already connected, and the traffic, are not affected.
- A token is checked when the connection opens, not after. Deleting the pod closes the connection.
- The three calls to Kubernetes are written with the standard library: the official client would be the largest dependency of the project.
