# 0057. Show the active settings to the administrators, never the secrets

## Context

The settings of the control plane and of the gateways are environment variables. To know which ones are active, someone had to open a shell on each machine and know the defaults by heart.

## Decision

- `GET /v1/settings` gives the active settings of the control plane that answers, and those of each gateway. It only reads: a setting still changes where the program is started.
- Only an administrator may read it. The settings name internal addresses and folders.
- Each program hides its own secrets before anything leaves it. The agent sends the settings of its gateway without them, and the control plane never knows them. For a secret, the answer only tells whether it is set.
- An address with an account or with parameters is hidden too, whatever the setting, because it may hold a password or a token.
- The agent sends the settings once for each connection: they do not change while the gateway runs.
- The lists are in [`internal/settings`](../../internal/settings/gateway.go) and [`controlplane/app/settings.go`](../../controlplane/app/settings.go), with the defaults. Tests compare them with [`docs/settings.md`](../settings.md), and with the defaults of the control plane.

## Consequences

- A new variable must be added to one of these lists, or the tests fail once `docs/settings.md` describes it.
- The defaults of the gateway are written twice: here and in its start script.
- With several instances of the control plane, the answer is about one of them.
- An older gateway sends nothing, and the answer says so.
