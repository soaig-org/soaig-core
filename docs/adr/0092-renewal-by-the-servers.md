# 0092. Let the servers of the services renew their certificates with ACME

## Context

The control plane signs the certificates of the services ([0091](0091-certificates-of-services.md)). Someone still copies each one to its server, before the previous one expires. nginx, Caddy, Certbot and many others already ask for their certificates with ACME (RFC 8555), so nobody has to install a program of ours.

ACME proves who asks with a challenge: the authority calls the name of the certificate. The control plane often cannot reach the servers, and should not need to.

## Decision

- The control plane is an ACME server, on the ports of the Admin API, under `/acme/`. It only speaks HTTPS.
- An editor turns the renewal on for a service, and receives the path of a directory, an identifier and a secret, shown once. The client gives them when it creates its account: ACME calls it external account binding. The secret takes the place of the challenge. An order is ready at once, and the control plane never calls the server.
- The secret only opens one thing: certificates of 90 days for the host that the service has now. An order for another name is refused. When an editor changes the host, the same secret opens the new name: withdraw it first if the new host is another server.
- One directory for each service, and not one for all: some clients keep a single account for each address, and one machine may serve several services.
- The secret works until someone withdraws it, for several clients if the service has several servers. To withdraw it refuses the accounts that it opened. What was signed is revoked like the rest, by an editor: a client cannot revoke, nor change its key.
- Any instance of the control plane answers any request. A nonce is a date that `encryption.key` encrypts, and the database only keeps the ones that came back with a right signature: a stranger writes nothing there.
- A service may begin 50 orders a day, the refused ones not counted. A client that restarts without end, and forgets its certificate each time, then receives an error that says so.
- `go-jose`, that the sign in with OpenID Connect already brings, reads the signatures. The rest of the protocol is a few hundred lines.

## Consequences

- When someone replaces the authority, the servers that renew change by themselves within two months. The former one can go after that.
- The server must reach the Admin API in HTTPS, with `SOAIG_ADMIN_TLS_LISTEN` or behind a proxy that keeps the host, and trust its certificate. `SOAIG_ADMIN_ALLOWED_IPS` counts there too.
- A control plane that is down stops the renewals, not the traffic: a client begins a month before the end.
- Whoever has the secret can pass for the service, on the network between the gateway and it. It opens no API, neither the one of Soaig nor the ones behind the gateway.
- `last_used_at` tells when a server last received a certificate, and a problem opens before the last one expires.
