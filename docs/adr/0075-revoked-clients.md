# 0075. Refuse a revoked client with the lists of its authority

## Context

With mutual TLS ([0072](0072-mutual-tls.md)), a stolen certificate opens a workspace until it expires. The only answer was to change the authority, and the certificates of every client with it. Authorities already publish what they revoke, in a standard format: the CRL.

## Decision

- An administrator gives the workspace the lists of its authorities, `client_revocations`, in PEM. The control plane refuses a list that none of the `client_authorities` signed: it would revoke nobody. It also refuses more than 256 KiB, since each snapshot holds the lists, and the version 1 of the format, which RFC 5280 left behind: `openssl ca` writes it when its configuration has no `crlnumber`.
- The gateway looks for the client, and for each authority between it and the root, on each request and not in the handshake. A list that arrives also counts for the connections that are already open.
- A list applies until another one replaces it, even after the date of its next update. To refuse everyone then would stop a workspace because a file is late, and to forget it would let a revoked client in again.
- Without `client_authorities`, the lists go away. A program that does not know them can still turn the check off.
- A snapshot with a list has the format 3. A gateway older than 0.12.0 refuses it and keeps the one that it has: it would otherwise let the revoked clients in. The others keep the format 1 or 2.

The gateway does not download the lists, nor ask the authority about each certificate (OCSP): both depend on another server when a client arrives, and the address comes from the certificate. A scheduled task can send a new list to the Admin API.

## Consequences

- A workspace without a list compares one empty field for each request.
- Nothing warns that a list is late: whoever revokes a certificate sends the new list.
- The certificates of the services that the gateway calls are not checked this way.
