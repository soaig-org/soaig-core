# 0085. Say which workspaces serve production

## Context

Teams use workspaces to separate their environments ([0021](0021-hosts-by-workspace.md) already keeps their hosts apart). Only the name of a workspace says whether it serves production. A name is easy to misread, and a change meant for a test then reaches real users.

## Decision

- An administrator may give a type to a workspace: `production` or `non-production`. There are only two: the question is whether real data goes through it. The name says which environment it is.
- The type is a label. It gives no right, forbids nothing and changes nothing in the gateways.
- A workspace without a type is normal, and says so. The ones that exist before the update have none: guessing would tell people that a production workspace is not one.
- The portal shows the type wherever someone chooses or opens a workspace.

## Consequences

- A cluster can still serve workspaces of both types. An administrator who wants gateways for production only gives them their own cluster.
- The type of a workspace that a person creates by signing up stays unknown until an administrator chooses it.
- The gateways need no update: a snapshot does not hold the types.
- The audit log keeps each change of a type.
