# 0008. Give people an account, a role by workspace, and keep a trace

[0061](0061-first-administrator.md) replaces a part of it: `SOAIG_ADMIN_TOKEN` is optional, and a link creates the first user.

## Context

The Admin API has one token. Everyone who holds it can do everything, nobody can be told apart, and removing one person means changing it for all. The portal needs people to sign in, and a team should only change its own workspace.

## Decision

- A user has a name and a password. An administrator manages the platform: users, workspaces, every configuration. The others have a role in each workspace: `editor` changes its configuration, `viewer` reads it. The workspace `*` stands for all of them.
- Two roles are enough. Rights by kind of object would be harder to understand than to live without.
- Signing in opens a session: a random token that expires after 12 hours, or as soon as the user signs out, changes password or is deleted. Scripts use tokens with a name and an end date, which carry the rights of their user.
- Only hashes are stored: PBKDF2-SHA256 for passwords, SHA-256 for random tokens. Both are in the standard library of Go.
- `SOAIG_ADMIN_TOKEN` stays. It creates the first user, and opens the door again when everyone is locked out.
- Each write records its author, the object, and the document before and after, in the same transaction. A change without trace cannot exist. Nothing in the API changes or deletes the trace.
- A workspace that a user cannot read answers 404, as if it did not exist. A write that a viewer attempts answers 403.

## Consequences

- Each request reads the session and the roles in the database: removing a right applies at once, and costs one query.
- Every command that changes the configuration has an author. With `SOAIG_ADMIN_TOKEN`, the author is `admin-token`: people should have their own.
- Roles protect the configuration of a workspace, not its traffic. Workspaces share the hosts and the paths of the gateways, and the strongest route wins, whatever its workspace: an `editor` must be trusted with the whole gateway.
- The trace grows forever. A duration will come if someone needs it.
- Single sign-on (OpenID Connect) can come later: it replaces the password, not the roles.
