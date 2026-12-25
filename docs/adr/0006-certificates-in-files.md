# 0006. Read public certificates from files, not from the control plane

[0052](0052-certificates-of-workspaces.md) replaces a part of it: the workspaces can also have certificates in the control plane.

## Context

A gateway that serves several hosts needs a certificate and a private key for each. The control plane could hold them, but every private key would then be in its database, in each snapshot and in the memory of anyone who can read the Admin API.

## Decision

Certificates are files on the gateway, in `SOAIG_CERTIFICATES_DIR`, one folder by certificate with `tls.crt` and `tls.key`. This is how Kubernetes mounts a TLS secret, and what cert-manager renews. Host names come from the certificate. The gateway reads the folder again every 10 seconds.

## Consequences

- The control plane never sees a private key.
- The tool that deploys gateways also deploys certificates. The portal cannot upload one.
- A certificate that cannot be used is refused with an error in the logs, and the previous one stays.
