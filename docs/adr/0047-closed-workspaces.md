# 0047. Close one workspace to a user who reads all the others

## Context

In [0008](0008-users-and-roles.md), the role of `*` applies to every workspace, and the one of a workspace replaces it there: an `editor` everywhere can be a `viewer` in one place. Nothing could replace it by no access. To keep one workspace from someone, an administrator had to give up `*`, name every other workspace, and come back for each new one.

## Decision

- The role `none` closes a workspace. It only exists for a workspace, not for `*`, where no role already means no access.
- The role of the workspace always wins over the one of `*`, whether it gives more or less.
- A closed workspace answers 404, as any workspace that the user cannot read.
- Someone to whom a workspace is closed must choose one to read the audit log, as those without the role of `*`.
- With an identity provider, the strongest right of the groups still wins: `none` in one group does not take away what another group gives.

## Consequences

- One general role and its exceptions describe the rights of a user, the next workspaces included.
- To close a workspace to someone of the identity provider, none of their groups may open it.
- An older control plane does not know `none`, and takes it for a right to read. Before going back to an older version, replace it: remove the role of `*`, and name the workspaces.
