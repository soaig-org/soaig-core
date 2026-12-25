# 0063. Let a gateway join with a token

## Context

A gateway needs a certificate before it can speak to the control plane. Someone ran `soaigctl certs`, copied a folder to each machine and changed its owner. An installation on one machine had one more container for that, and the gateway could read the key of the authority in the shared folder. Since [0062](0062-certificate-renewal.md), the control plane can sign certificates itself.

## Decision

- At its first start, a control plane whose folder holds no key creates its authority and all its keys there. It refuses to when its database was already used: the keys were lost, and new ones would cut off every gateway.
- An administrator creates a **join token**. For one gateway, it gives a name, works once and for an hour. For a cluster, it works for any number of gateways until its end, a year at most, or until someone revokes it: Kubernetes creates pods without asking.
- The token holds the public key of the authority and a secret. The gateway only speaks to a control plane that this key vouches for, and sends its secret after that. The database keeps a hash of the token.
- The gateway draws its key and sends a certificate request, `Join`. It keeps the certificate, the authority and the key that checks the snapshots beside its snapshot. The token is of no use afterwards.
- A token that works once accepts the same key again, because the answer may have been lost.
- A gateway that joined checks the name `soaig-control-plane` in the certificate of the control plane, and not its address. Any address works.
- With `SOAIG_JOIN_TOKEN_FILE`, the control plane writes a token of an hour in a file, and replaces it every half hour. The gateways of the same machine read it in a small shared volume. Their name comes from their key.
- An administrator removes a gateway. The database then lists the first certificate of its line, and the control plane refuses all of them. A new token with the name of a gateway that stopped does the same to the old one.

The control plane could accept unknown gateways and wait for a click. Nothing would tell which one to accept, and the gateway would not know that it speaks to the right control plane.

## Consequences

- With `ca.key`, a client without certificate can open a TLS connection to the port 8005. It can only call `Join`.
- Whoever steals a token before its use receives the configuration, with the keys that it holds. The one of a cluster only opens the workspaces of this cluster.
- The folder of the control plane is as precious as its database. Save both.
- Several instances of the control plane must share the same folder. The second one refuses to start with an empty one.
- A gateway that loses its folder, or that stays stopped until its certificate ends, needs a new token.
- The files of `soaigctl certs` still work, and win over a token. A token needs the authority of Soaig: with another one, its owner gives the certificates.
