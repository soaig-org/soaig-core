# 0052. Keep the certificates of the workspaces encrypted in the control plane

Replaces a part of [0006](0006-certificates-in-files.md): files remain a source of certificates, not the only one.

## Context

A workspace has its own hosts, but its HTTPS depended on who deploys the gateways: each certificate was a file on each of them. An administrator who opens a workspace for a team wants to give it its certificate at the same place. The first decision refused it, because every private key would be in the database, in each snapshot and in the memory of anyone who can read the Admin API.

## Decision

- An administrator adds certificates to a workspace with the Admin API. A certificate is only used for the hosts of its workspace: one that names the host of another workspace takes nothing from it.
- The private key is encrypted in the database with AES-256-GCM, and bound to its workspace and its name. The keys are in `encryption.key`, a file beside `signing.key`. The database alone, or its backup, reveals nothing. Without this file, the control plane refuses certificates and does all the rest.
- No answer, no line of the audit log and no log holds a private key. The API refuses one that seems to have crossed a network in clear.
- Certificates never enter a snapshot: the database keeps the old snapshots in clear. They have their own message, signed too, and a gateway of a cluster only receives those of its workspaces.
- The agent writes them beside the snapshot, in a file that only the user of the gateway can read. The gateway reads it again every 10 seconds, without a reload.
- For the same host, a file of `SOAIG_CERTIFICATES_DIR` wins, then the certificate that lasts the longest.
- `SOAIG_HTTPS=on` opens the port of HTTPS without a default certificate. A host without certificate then receives one that no client trusts.

## Consequences

- Losing `encryption.key` loses the private keys: keep it with the authority. The control plane then sends no list any more, the gateways keep the one that they have, and the API shows which certificates to add again.
- The first line of `encryption.key` encrypts, and all of them decrypt. A new key goes on the first line, and the control plane encrypts everything again when it starts.
- The private keys are in clear on the disk of the gateways that use them, as they are with files, and in the memory of the control plane.
- A certificate with a wildcard covers one level of names, even when the host of the workspace covers more.
- A gateway older than this decision ignores the message, and keeps its default certificate.
