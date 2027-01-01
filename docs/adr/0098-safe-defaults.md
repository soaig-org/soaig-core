# 0098. Start a new installation with the safe defaults, and leave the others as they are

## Context

Several protections waited for an administrator to find them: the end of the sessions that nobody uses, `Strict-Transport-Security` and the retention of the audit log ([0094](0094-traces-of-access.md), [0096](0096-sessions-of-browsers.md)), and the second factor ([0065](0065-second-factor.md)). The sign in over plain HTTP only gave a warning in the log. They were off so that an update breaks nothing. But most installations keep the defaults, and a new one has nothing to break.

## Decision

- A new installation asks for nothing to be safe:

  | What | Default | To change it |
  | --- | --- | --- |
  | Second factor of the people who have a password | an application | the settings of the portal, `PUT /v1/second-factor` |
  | Browsers of other machines that come in HTTP | refused | `SOAIG_ADMIN_HTTPS_ONLY` |
  | `Strict-Transport-Security`, in HTTPS | sent | `SOAIG_ADMIN_HSTS` |
  | Session that nobody uses | ends after 30 minutes | `SOAIG_SESSION_IDLE_MINUTES` |
  | Audit log | kept for 365 days | `SOAIG_AUDIT_RETENTION_DAYS` |

- An installation that is updated keeps what it had. The migration notes in the database whether it found one. Without a value for one of these settings, it is off, the log of each start names it, and the portal shows `off`. Nobody is locked out by an update, and no audit log is cut without a decision.
- There is no switch for all of them: each setting says what it does, and `off` refuses it.
- A browser tells in `Origin` how it reached the page, with everything that it sends. This works behind a proxy that the control plane does not know. Everything but a reading is refused in HTTP, so no session opens, except from its own machine: `localhost`, or an address such as `127.0.0.1`. That leaves the port that `kubectl port-forward` or `ssh -L` opens. Signing out stays possible. A link of `admin-link` that arrives in HTTP stops working. The portal reads `https_only` with the ways to sign in, and says it before anybody types a password.
- The scripts send no `Origin`, and are not refused: the control plane cannot tell a clear connection from the one of a proxy in HTTPS. The warning of the log stays.
- The link of `admin-link` still opens the first session without second factor. The next sign in with the password asks for the application.

## Consequences

- Whoever opens the port 8001 of a new installation to other machines needs HTTPS in front of it, or `SOAIG_ADMIN_TLS_LISTEN`, before people can sign in.
- Browsers apply `Strict-Transport-Security` to every port of a host. When the gateway serves HTTP to browsers under the name of the portal, give the portal its own name, or set `SOAIG_ADMIN_HSTS` to `off` before the first visit: a browser keeps the rule for a year. Without a proxy, `https://localhost` does not send it, because other programs use this name.
- A new installation without `encryption.key` cannot keep an application, so its people cannot sign in with a password. Every way to install Soaig creates this file. The link of `admin-link` and `SOAIG_ADMIN_TOKEN` still open the door.
- A database restored from an older version counts as an older installation.
