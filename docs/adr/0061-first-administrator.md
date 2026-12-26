# 0061. Create the first administrator from a link

## Context

The control plane did not start without `SOAIG_ADMIN_TOKEN` ([0008](0008-users-and-roles.md)). Who tried Soaig had to generate a secret, keep it, then paste it in the portal to create a first account. This token opens everything, never expires and belongs to nobody.

A portal that lets its first visitor become the administrator would be simpler, and would give the gateway to the first stranger who finds it.

## Decision

- The command `soaig-control-plane admin-link` writes a link, that works once, for an hour. It opens the portal, where the person chooses a name and a password.
- Only who can run a command beside the control plane gets the link. This person can already read its database and its keys: the link gives nothing new.
- The link creates an administrator. With the name of a local account that exists, it gives it the new password and all the rights: the same command helps who lost a password. It does not change an account of the identity provider.
- A new link replaces the previous one. The database only holds the hash of its code, which follows a `#` in the address, where no server receives it.
- `SOAIG_ADMIN_TOKEN` is optional. It keeps working, for scripts and for the installations that have it.
- The key that encrypts the `state` of a sign in at the identity provider ([0010](0010-openid-connect.md)) comes from the key that signs the snapshots, which every instance has.
- `GET /v1/session/methods` tells that nobody has an account yet, so that the portal explains the command.

## Consequences

- Nobody has a secret to prepare before the first start.
- A stranger who reaches the portal learns that it has no account yet, and can do nothing with it.
- The audit log names `admin-link` as the author. Nobody can take this name.
- While instances of two versions run together, a sign in at the identity provider that begins on one and ends on the other fails. The person tries again.
