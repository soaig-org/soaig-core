# 0002. Configure gateways with signed snapshots, through a local agent

## Context

Gateways need their configuration within seconds, over an authenticated channel. OpenResty has no gRPC client in Lua.

## Decision

A small Go process, `soaig-agent`, runs in the gateway container. It opens one gRPC stream to the control plane over mutual TLS. The common name of its certificate is the identity of the node.

The control plane sends complete snapshots, never differences. A snapshot is a JSON document signed with Ed25519. The agent checks the signature, writes it beside the active one and asks the gateway to load it, over a Unix socket private to the container.

One worker validates the file before any worker uses it. It only replaces the previous file once it is accepted. If it is refused, the error is reported.

## Consequences

- A node is always in one known version, whatever messages it missed.
- The size of a snapshot grows with the configuration. If it becomes a problem, differences can be added to the protocol.
- A crash of the agent does not affect traffic. The entrypoint starts it again.
- Stealing access to the database is not enough to configure gateways: the signing key is also needed.
