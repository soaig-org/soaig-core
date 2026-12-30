# 0072. Check who calls in the TLS handshake, on both sides

## Context

Banks, partners and internal networks ask for mutual TLS: the client shows a certificate, as the server does. Soaig could neither ask one from the clients of a workspace, nor show one to a service, nor accept a service whose certificate comes from a private authority. Most workspaces need none of it, and must not pay for it.

## Decision

**Clients of a workspace.** An administrator gives a workspace the certificates of its authorities, `client_authorities`. Its routes then only answer to clients that show a certificate signed by one of them.

- It needs a list of hosts: the handshake only knows the name that the client asks for. The gateway asks for a certificate on these names, and on no other.
- The handshake goes on without a certificate, or with a bad one, and the gateway answers `403` with words. A broken handshake says nothing to the person who looks for the problem.
- What counts is the route, not the name in the handshake. The session of TLS carries the mark of the authorities that it was checked with. A request on a connection opened for another host, or before the authorities changed, gets `421`, which tells the client to open a new one. When the hosts or the authorities change, the sessions from before are not resumed any more, on any host: a resumed handshake never asks for a certificate. Each worker learns it at its first complete handshake, or else with one `421`. Without TLS, it gets `403`.
- No session with a mark is resumed: each connection checks the certificate again, and an expired one is refused.

**Services.** A service names the certificate that the gateway shows, `client_certificate`, and may list the only `authorities` that can sign its own.

- The certificate and its key come from a file of `SOAIG_SECRETS_DIR`, or from the control plane, where a certificate of a workspace now has a purpose: `server` or `client`. The file wins, as for the hosts. The control plane sends them as it sends those of the hosts, never in a snapshot.
- Without the certificate, the call fails with `503`. The gateway never calls the service as an unknown client.
- A connection to a service is only used again with the same name, the same authorities and the same certificate.
- The control plane refuses to delete a certificate that a service names.

**Older gateways.** A snapshot that uses any of this has the format 2. A gateway that does not know it refuses the snapshot and keeps the one that it has. It would otherwise ignore the new fields, and open the workspace to everyone. Other snapshots keep the format 1.

A plugin could not do this: the certificate is asked before there is a request, and shown when nginx opens the connection.

## Consequences

- A gateway without mutual TLS compares one empty field for each request. A host with mutual TLS pays a complete handshake for each new connection.
- It does not work behind a load balancer that ends TLS: the gateway then never sees the certificate.
- There is no revocation list. To shut out one client, let its certificate expire, or change the authority. Give short lives to these certificates.
- The certificate opens the door, it does not name a consumer: the plugins do it, as before.
- Two workspaces that share a host and have different authorities do not work together: the first by name decides what the handshake asks, and the other refuses everyone.
- A gateway that reads a file has no settings of workspaces, so it cannot ask for certificates. It can show one, from `SOAIG_SECRETS_DIR`.
- `authorities` needs `https`: nginx has no such check for `grpcs`, whose services need a public authority.
- The health check of an upstream in HTTPS shows no certificate, and only knows the public authorities. Check it over HTTP, or on a port that asks for none.
