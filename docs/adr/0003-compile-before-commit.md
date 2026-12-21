# 0003. Compile the whole configuration before each commit

## Context

Checking entities one by one lets a database reach a state that no gateway can run: a route without service, two plugins in conflict. The error then shows up later, on the gateways.

## Decision

Each write takes a lock, applies its changes in a transaction, and compiles the complete configuration. If the compilation fails, the transaction is cancelled and the caller gets the list of problems. Otherwise, the changes and the new snapshot are committed together.

Entities are JSON documents in one table. They refer to each other by name. The compiler, not the database, checks references. The command line uses the same compiler, so `soaigctl validate` gives the same verdict without a database.

## Consequences

- What is in the database can always be published.
- Writes are serialized, and their cost grows with the size of the configuration. Bulk changes should use `PUT /v1/workspaces/{workspace}/config`, which compiles once.
- Names are immutable. Renaming means creating and deleting.
