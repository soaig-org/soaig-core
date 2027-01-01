# 0096. Keep the session of a browser in two halves, and let it end when nobody uses it

## Context

The portal kept the token of a session in the storage of the tab, which any script of the page can read. The strict policy of the portal lets no foreign script in, but a second barrier is worth having. A session also lasted 12 hours, used or not, and nothing said that the portal was only served in HTTP.

A cookie that scripts cannot read (`HttpOnly`) is the usual answer. Alone, it brings two other problems. The browser also sends it for the requests that another site makes, and to every port of the same host: the gateway often runs there, and would give the cookie to the services behind it.

## Decision

- `PUT /v1/session` cuts the token of the request in two halves with a random key (exclusive or). A cookie keeps one, `HttpOnly`, `SameSite=Strict`, and `Secure` in HTTPS. The page keeps the other one, and sends it in `Authorization: Session <key>`. One half says nothing about the token.
- Each key has its own cookie, so each tab keeps its own session, as before.
- The control plane stores nothing more. It works for a session, for the token of a user and for `SOAIG_ADMIN_TOKEN`.
- The scripts keep sending their token as before.
- `SOAIG_SESSION_HOURS` and `SOAIG_SESSION_IDLE_MINUTES` say when a session ends. By default, it lasts 12 hours and nothing watches its use, as before. The use is written at most once a minute, and only with this setting. The portal closes by itself when nobody touches it for this long, because it asks for news without anybody.
- `SOAIG_ADMIN_HSTS` is off by default: the browsers apply this rule to every port of a host, which would cut a gateway that serves HTTP under the same name. [0098](0098-safe-defaults.md) changes these defaults for the new installations.
- The control plane warns at its start when no setting speaks of HTTPS. HTTP still works.

## Consequences

- A script that would run in the page could still use the session while the page is open. It could not take it away.
- Whoever only has a copy of the cookies, or only the storage of the tab, has nothing.
- The browser keeps the cookie of a closed tab until the end of its session. Without the key, it is useless.
- The portal of 0.13.0 needs a control plane of 0.13.0. They are in the same image.
