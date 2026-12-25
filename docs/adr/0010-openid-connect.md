# 0010. Sign people in with an OpenID Connect provider

[0060](0060-first-administrator.md) replaces a part of it: the key of the `state` parameter no longer comes from `SOAIG_ADMIN_TOKEN`.

## Context

A company already has a directory of its people. With one account more in Soaig, an administrator must create each of them, and remember to delete those who leave.

## Decision

- The control plane is the OpenID Connect client, with the authorization code flow, PKCE and a secret. The portal gets the same session as with a password, and never sees the tokens of the provider.
- An administrator gives rights to the groups of the provider. Those of several groups add up, and a person without right cannot sign in. The rights are computed when the person signs in: changing a group closes the sessions of all the people of the provider.
- A person is recognized by the issuer and the subject, which never change. The name is only for people: a person cannot take the name of another account.
- An external account has no password and no token here, since a token would outlive the departure of its owner. Scripts use a local account.
- `SOAIG_ADMIN_TOKEN` and local accounts stay. They open the door when the provider is down.
- What must be remembered while the person is at the provider travels in the `state` parameter, encrypted with a key derived from `SOAIG_ADMIN_TOKEN`. Any instance can finish what another began, and strangers cannot fill the database.
- The browser comes back to the portal with a code, exchanged once within a minute for the session. The portal must also show the text whose hash it gave at the beginning, so a code read in a history or sent to someone else is useless.
- [go-oidc](https://github.com/coreos/go-oidc) checks the identity tokens. Writing this part by hand would save three modules and risk a hole.

## Consequences

- Someone who leaves the directory keeps an open session for 12 hours at most. Deleting the account closes it at once.
- The names of the groups must match exactly those that the provider sends, slashes included.
- The control plane must reach the provider. It starts without it, and reads its settings at the first sign in.
