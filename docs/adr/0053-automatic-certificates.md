# 0053. Let the control plane obtain the certificates of the workspaces

## Context

[0052](0052-certificates-of-workspaces.md) lets an administrator give a certificate to a workspace. Someone must still obtain it and renew it in time. Authorities such as Let's Encrypt do this with a protocol, ACME, once they see that the one who asks serves the host. Any gateway may receive this verification, and none of them knows the others.

## Decision

- A switch of the workspace, `automatic_certificates`, asks a certificate for each of its hosts that has no valid one from an administrator. It is off by default: nothing leaves the control plane without it.
- The control plane alone speaks to the authority. The gateways need no access to the Internet, and hold no account. The library is `acmez`, which has no dependency outside the ones of the Go project.
- The proof is the one on the port 80, `HTTP-01`. Its answer is made of the token, which is in the address of the request, and of the thumbprint of the account, which never changes and is not a secret. The control plane gives this thumbprint to the gateways with the certificates, before it asks for anything. Any gateway then answers any verification, without knowing that one runs.
- A gateway answers before every plugin, for these hosts and this path only.
- One certificate for each host: a host whose DNS is wrong does not block the others.
- The control plane first asks for the proof itself. When the DNS does not know the host, or when something else answers, it does not bother the authority, which limits the failures, and looks again 5 minutes later. When it cannot reach the host, it lets the authority try.
- After a refusal, it waits for one hour, then twice as long each time, up to one day.
- The authority says when to renew, with ARI. Without this advice, a certificate is renewed after two thirds of its life.
- Several instances of the control plane share the work with the database: one takes a host for 15 minutes.
- `SOAIG_ACME_DIRECTORY` chooses another authority. The tests of this repository only use one that runs beside them.

## Consequences

- Hosts with a wildcard need a proof in the DNS, which no gateway can give: they keep a certificate from an administrator.
- Every gateway that receives the traffic of the host must serve HTTPS with Soaig, and be reachable on the port 80. A load balancer that ends TLS needs its own certificate.
- The authorities publish the name of each host that they sign.
- The key of the account and the private keys are encrypted with `encryption.key`. When this file is lost, the control plane obtains everything again: only the certificates of the administrators must be added.
