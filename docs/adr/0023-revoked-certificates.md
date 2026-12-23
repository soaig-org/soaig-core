# 0023. Refuse revoked certificates with a standard list, in a file

## Context

The certificate of a gateway is valid for one year. When a gateway is stolen, nothing could stop it from receiving the configuration, except a new authority for the whole fleet. TLS also checks a certificate only when the connection opens, and an agent keeps its connection for months.

## Decision

- The control plane reads `crl.pem` in `SOAIG_TLS_DIR`, a list of revoked certificates in the standard format (CRL), signed by an authority that it trusts. The file is optional. Any authority can write one, and `soaigctl certs --revoke NAME` does it for the authority of Soaig.
- The file is read again every 10 seconds, as the certificates and the keys of the services are ([0006](0006-certificates-in-files.md), [0012](0012-secrets-in-files.md)).
- A list that is damaged or that disappears is reported in the logs, and the previous one stays. At the start, a damaged list stops the control plane.
- The date of the next update in the list is not checked. An old list must not cut the whole fleet from its control plane.
- Each open connection is checked every 10 seconds, for revocation and for expiry. The control plane then closes the connection, not only the stream: the agent would otherwise come back on it, with the same certificate.
- The authority remembers the certificates that it issues to gateways, in `issued.pem`. Revoking a name revokes all of them, and the name can receive a new one.

The Admin API could hold the list instead. It would then need the serial numbers of certificates that it did not issue, and an operator who has an authority already has a tool that writes this file.

## Consequences

- A revoked gateway receives nothing more within 20 seconds. It keeps the configuration that it already has, and serves it: the keys of the consumers that it held must be changed.
- Every instance of the control plane needs the file.
- A gateway whose certificate expires loses its control plane at once, not at its next connection. Its traffic goes on.
- The gateways of a cluster share a certificate: they are revoked together.
- Pods have no certificate. Delete the pod, or remove its service account from the cluster.
