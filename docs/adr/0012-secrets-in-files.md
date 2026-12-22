# 0012. Read the keys of other services from files, not from the configuration

## Context

A gateway in front of an LLM provider presents a key that costs money when it leaks. In the configuration of a plugin, this key would be in the database, in each snapshot, in the exported files and in front of everyone who can read the workspace.

## Decision

A plugin names a secret, and the gateway reads it in a file: `SOAIG_SECRETS_DIR/<workspace>/<name>`. This is how Kubernetes mounts a secret, one folder for each workspace. The gateway reads the folder again every 10 seconds. The SDK only gives a plugin the secrets of the workspace of the route.

## Consequences

- The control plane never sees a key. It cannot say that one is missing either: the gateway answers 503 and writes it in its logs.
- The tool that deploys gateways also deploys the keys. The portal cannot set one.
- An editor of a workspace chooses the services that receive its secrets. The folder by workspace keeps them away from the secrets of the others.
- Existing plugins that take a secret in their configuration, such as the headers of `http-log`, do not change.
