# 0071. Announce the signing keys to the gateways

## Context

The control plane signs every configuration with the key of `signing.key`, and a gateway only accepted the one key of its `signing.pub`. To replace the key, both files had to change everywhere at the same time. A gateway that was missed refused every new configuration.

## Decision

- `signing.key` may hold several keys, as `encryption.key` does. The first one signs, and the gateways trust all of them.
- The control plane announces its public keys in the first message of each connection. Each key signs the whole list. A gateway that trusts one of them trusts this list from then on, and nothing else: a key that left the list is refused.
- The gateway keeps the list beside its snapshot, never in `SOAIG_TLS_DIR`, which may be read only. If the administrator changes `signing.pub` in this folder, the new file wins.
- `soaigctl rotate-signing-key` adds a key at the top of the file, and removes the previous ones with `--finish`. The administrator restarts the control plane after each of the two.
- When it starts, the control plane signs the last configuration again if another of its keys signed it. The previous key can then go.

The Admin API could change the key instead. The key would then be in the database, and whoever reads the database could configure the gateways ([0002](0002-agent-and-snapshots.md)).

The key could also change by itself, as the certificates do ([0062](0062-certificate-renewal.md)). It has no end date, so nothing forces it, and the instances of the control plane would have to share the new one.

## Consequences

- Replacing the key takes two restarts of the control plane. The gateways keep serving, and no file has to change on them.
- A gateway that is away when the key changes learns it when it comes back, as long as the previous key is in the file. After that, it needs the new `signing.pub`, or an empty folder and a new token.
- A gateway that loses its folder starts again with its `signing.pub`. Replace this file before the previous key goes.
- The versions 0.9.0 and before do not know the announcement. They work as long as the key does not change, and refuse what a new key signs. The portal shows this error. Update the gateways first.
- Until the previous key is removed, whoever stole it can still sign configurations. To send them, they must also pass for the control plane, with its certificate.
- People who are signing in through OpenID Connect while the key changes must start again: the same key protects this step.
