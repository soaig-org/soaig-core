# 0091. Sign the certificates of the services of a workspace

## Context

The gateway checks the certificate of a service with public authorities, or with those of its `authorities` ([0072](0072-mutual-tls.md)). An internal API has no public certificate. Its team must then run an authority, sign for each server, and copy the certificate of the authority into each service. Many give up, and leave the traffic between the gateway and the API in clear. The control plane already signs for the clients of a workspace ([0090](0090-certificates-of-clients.md)).

## Decision

- An administrator may give each workspace one authority for its servers. It is not the one of its clients: it only signs servers, so that a stolen key of a server never opens the workspace. One for each workspace, because an editor signs with it: with a single one, the editor of a workspace could pass for the services of the others.
- Its key is kept as the one of the clients: encrypted in the database with `encryption.key`, never shown, never sent to the gateways.
- An editor creates the certificate of a service, not of a name: the control plane writes the host of this service, a DNS name or an address. It lives for a year at most. The private key is shown once, or stays on the server, which sends a request (CSR).
- A service trusts this authority with `workspace_authority`, next to its own `authorities` if it has some. It is a switch and not a certificate in the configuration: a file goes from one workspace to another without a change, and nobody edits the services when the authority changes. The control plane writes the authorities in the snapshot, and refuses the switch in a workspace that has none.
- To replace the authority keeps the former one until an administrator removes it. The gateways accept both meanwhile, and each server changes its certificate when it can. There are two at most: a third replacement asks to remove the former first.
- An editor revokes a certificate. The gateways refuse it for the next request, also when they had a connection open: the name of a pool of connections holds what was revoked.
- The health checks in HTTPS accept what the services of the upstream accept, when each of them names its own authorities. If one wants a public authority, the targets have such a certificate and the checks do not change. Without a `host`, they then ask for the name of the service, the first one if there are several. The HTTP client of the gateway only knows one set of authorities, so nginx sends these checks, as it does for gRPC.
- A service of another workspace may name this authority in its `authorities`. What the authority revoked then comes with it.
- An authority that was removed or deleted is refused for good in `authorities`, as the one of the clients: the servers that it revoked would come back otherwise. Nothing removes it while a service names it.
- A problem opens before the end of the last certificate of a service, as for the clients.

## Consequences

- A snapshot that revokes a server has the format 4. An older gateway refuses it and keeps the one that it has. Without revocation, nothing changes for it, except that its health checks still only accept public authorities.
- A gateway that runs without control plane knows no authority of a workspace: with `workspace_authority` in its file, it refuses the servers that only this authority signed.
- To delete the authority forgets what it revoked. Nothing deletes it while a service trusts it.
- Whoever goes back to a version of the control plane without this feature closes the services with `workspace_authority` at the first change of the configuration: their servers have no public certificate.
- Not with `grpcs`: nginx gives no way to choose the authorities there, as in [0072](0072-mutual-tls.md).
- Someone still copies each new certificate to its server, unless it renews by itself, see [0092](0092-renewal-by-the-servers.md).
