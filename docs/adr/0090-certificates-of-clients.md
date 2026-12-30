# 0090. Sign the certificates of the clients of a workspace

## Context

A workspace can ask its clients for a certificate ([0072](0072-mutual-tls.md)) and refuse the ones that were revoked ([0075](0075-revoked-clients.md)). Someone still has to run an authority: keep its key, sign, write the revocation lists. Many teams have none, and the usual answer, a few `openssl` commands, leaves the key of the authority in a folder.

## Decision

- An administrator may give each workspace one authority. It is not the one of the gateways: a client never gets closer to the control plane. It only signs clients, for one workspace, and no other authority.
- Its key is encrypted in the database with `encryption.key`, as the keys of the certificates. No API shows it, and the gateways never receive it.
- An editor of the workspace creates and revokes the certificates of its clients, as they create its API keys. Only an administrator creates, replaces or deletes the authority, and turns the check on.
- The control plane does not keep the key of a client. It shows it once, and only on HTTPS or to localhost. A client that wants to keep its key sends a request (CSR) instead. Only the public key of the request counts: the workspace chooses the name, the life and the usage.
- A certificate lives for 90 days unless the caller says otherwise, and a year at most. A problem opens 14 days before the end, or in the last third of a shorter life.
- To create the authority changes nothing for the traffic. The check starts when its certificate is in `client_authorities`, alone or next to others, so there is no second setting that could contradict the first.
- A revocation writes the list of the authority again, and the gateways receive it next to `client_revocations`. The control plane only writes it when someone revokes, see [0080](0080-limits-of-the-designs.md). A workspace that uses the authority of another one receives its list too.
- To replace the authority changes `client_authorities` in the same transaction: the workspace refuses every former certificate, and never opens to everyone in between.

## Consequences

- The gateways, their protocol and the format of the snapshots do not change.
- Whoever has the database and `encryption.key` can sign clients of every workspace. Without `encryption.key`, nobody can sign or revoke, but the gateways keep serving. The way out is to replace the authority.
- Whoever goes back to a version of the control plane without this feature loses what these authorities revoked, at the first change of the configuration.
- An authority that is deleted takes the list of what it revoked with it. Nothing deletes it while a workspace uses it, and `client_authorities` refuses for good an authority that was replaced or deleted. The clients that it revoked would come back otherwise, for instance from a page of the portal that was open before.
- Whoever edits a workspace whose authority other workspaces use can let clients in there too.
- The gateway does not tie a certificate to a consumer. A certificate opens the workspace, and an API key still tells who calls.
- Not done, until someone needs them: renewal by the client itself (ACME, EST), and files in PKCS #12.
