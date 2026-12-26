# 0062. Let the control plane renew the certificates of the gateways

Replaces a part of [0007](0007-pods-identified-by-kubernetes.md): the control plane holds the key of the authority, when the administrator gives it. Pods still have no certificate.

## Context

The certificates that link the gateways and the control plane end. Someone had to run `soaigctl certs` again, and copy files to each gateway. Forgetting it cuts a gateway from its configuration. An alert only tells it sooner, and a short lifetime makes the work more frequent.

Whoever renews a certificate needs the key of the authority. It was only in a folder to keep offline.

## Decision

- `soaigctl certs` and `soaigctl kubernetes-certs` put `ca.key` in the folder of the control plane. Without this file, nothing is renewed and everything else works.
- At half the life of its certificate, a gateway draws a new key and sends a certificate request, `RenewCertificate`, over the connection that its current certificate opened. The control plane keeps the name, the cluster and the lifetime of that certificate, and ignores what the request says about them. The private key never leaves the gateway.
- The gateway writes the result beside its snapshot, never in `SOAIG_TLS_DIR`, which may be read only. The most recent certificate wins, so an administrator can still give another one.
- A renewed certificate holds the serial number of the first of its line. Revoking that one, the only one that `soaigctl` knows, revokes them all.
- The control plane renews its own certificate in memory. Each instance has its own, and nothing is shared.
- An authority in the last third of its life, which is ten years, gets ten more, with the same key. Gateways receive its new certificate with theirs, and refuse an authority that has another key.

An intermediate authority would let the first one stay offline. The existing authorities forbid it, and it would end too: the same work, less often.

## Consequences

- Whoever steals the folder of the control plane can create gateways, until the authority is replaced. That folder already held the key that signs the configuration, which asks for the same replacement.
- A gateway that is stopped until its certificate ends, or that loses its folder after that, needs a new one from the administrator. The monitoring tells when the certificate of its files is over, with the lowest severity: nothing is broken yet.
- An existing installation must run `soaigctl certs` once more, with the same options. In Kubernetes, the scheduled job does it. The control plane reads `ca.key` when it starts.
- With another authority than the one of Soaig, whoever runs it renews the certificates.
- The gateway uses its new certificate at its next connection. The control plane closes the open one when the old certificate ends, and the gateway comes back a second later.
