# 0041. Send the problems by email, from the control plane

## Context

The control plane finds the problems ([0039](0039-monitoring.md)). A small team without Prometheus and Alertmanager wants to know them without opening the portal.

A plugin of the gateway cannot do it: a gateway that is down says nothing, and ten gateways would send the same email ten times.

## Decision

- The control plane gives the emails to an SMTP server, when `SOAIG_SMTP_SERVER` is set. Without it, nothing runs.
- The server and its password are in the environment, as the secret of the identity provider. They are not in the database, and the API never shows them.
- The connection uses TLS. A server that does not offer it receives nothing. `SOAIG_SMTP_TLS=off` accepts a relay on a private network, and then refuses a password.
- The administrator chooses who receives everything, and the editors of a workspace who receives its problems and those of the gateways that serve it. Each list has its lowest severity.
- A person receives one email when a problem begins and one when it ends. What begins at the same time is in the same email: a fleet that falls does not fill a mailbox.
- A new address receives a first email. It proves that the emails leave, and nobody is added without knowing it.
- The emails wait in the database until the server accepts them. Each one is taken by a single control plane. After a failure it is tried again, less and less often, for a day.
- The text is the one of the problem: no path and no field of a request.

## Consequences

- A crash between the answer of the server and the end of the work sends an email twice, with the same identifier. The other order would lose it.
- When the server refuses the emails, only the logs of the control plane say it.
- An editor of a workspace can make Soaig write to any address. The text is fixed, there are 20 addresses at most, and the audit log keeps who changed the list. It holds the number of addresses, not the addresses: it is never deleted.
- When the control plane is down, no email leaves. Watch it from elsewhere, as [0039](0039-monitoring.md) says.
