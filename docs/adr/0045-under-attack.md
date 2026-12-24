# 0045. Slow down the clients without a key during an attack, with a plugin that stops by itself

## Context

The limits by address ([0043](0043-floods.md)) let an attack pass when it comes from many addresses, each below its limits. During such an attack, the API should stay available for the clients that it knows, even if the others wait. Limits this strict would hurt on a normal day: somebody turns them on, and must not forget to turn them off.

## Decision

- A plugin, `under-attack`, rather than a mode of the gateway. The Admin API, the rights, the audit log and the lists of plugins by workspace apply to it as they are, and it costs nothing where it is not used.
- The time when it ends is in its configuration, `ends_at`. Each gateway compares it with its clock. It ends on time when the control plane is down, which may well happen during an attack.
- A client is known when a plugin before this one accepted its credential, or when it sends a valid API key on a route that asks for none. The plugin does not name this consumer to the service: turning it on must not change what the service receives.
- The clients without a key have a limit by address, then one for all of them together. They are only refused outright on request, with `refuse`.
- It runs after the authentication. What the authentication refuses never reaches the service, and only the plugins before this one know the tokens of `jwt`.

## Consequences

- A valid token of `jwt` is worth a key, even when it belongs to no consumer. Where the identity provider lets anybody sign up, an attacker can get one: the limits of the other plugins still apply to it.
- The limits are counted by each gateway alone: with more gateways, more requests pass.
- The gateways still answer each request. An attack larger than what they can refuse, or than the Internet connection, must be stopped before them.
- Requests with a wrong key get their 401, and are not counted for the bans.
- The page Security shows the refused requests under a name of their own, `under_attack`: they are not suspicious one by one.
- After its end, the plugin stays in the configuration, without effect, and can start again with the same settings.
