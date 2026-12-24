# 0048. Show who manages a workspace to everyone who reads it

## Context

Someone who works in a workspace, or finds a problem there, needs to know who to ask. The accounts have a name and an email address, but only an administrator reads them ([0008](0008-users-and-roles.md)).

## Decision

- An administrator may choose one user as the manager of a workspace. It is a contact, not a role: it gives no right, and the manager may have none in the workspace.
- Everyone who may read the workspace sees the name and the address of its manager, and of no other user. The public status page does not show them.
- The manager is a user, not a free text: the address follows the account, or the identity provider.
- A workspace without manager is normal. Deleting a user leaves their workspaces without one, and is never refused for it.
- Soaig sends nothing. The portal opens a message in the email program of the person.

## Consequences

- Before choosing a manager, an administrator must know that the members of the workspace will see their address.
- Someone without an account cannot be the manager.
- The gateways need no update: a snapshot does not hold the managers.
- The audit log keeps the name of the user, never the address. The end of a manager, when their account is deleted, only shows as the deletion of the user.
