# 0077. Let each gateway choose how often it reports

## Context

Every gateway sent its state every 10 seconds, and was offline after 30 seconds of silence. Both values were in the code. People who watch the portal want to see a change sooner. Others have many gateways, or a slow network, and prefer fewer reports.

## Decision

- `SOAIG_REPORT_PERIOD` is a setting of the gateway, `5s` by default, from `1s` to `60s`. A gateway behind a slow link can have its own value.
- The gateway tells its period when it connects, and the control plane keeps it beside its state. A gateway is offline after three missed reports. Nothing has to be set twice.
- It is never offline before 30 seconds, even with a short period: when the control plane restarts, an agent may take more than 10 seconds to come back, and a restart must not look like the fall of the whole fleet.
- One minute is the maximum: the activity of the services covers the last two minutes, so a longer period would hide some of it.

A setting of the control plane, sent to every gateway, was considered. It gives one value to gateways that do not have the same needs, and adds a message to the protocol.

## Consequences

- Twice as many reports by default. Measured on a shared machine with 4 CPUs, a small report of 5 KB takes 0.5 ms to save, and one with 2000 services and 2000 pairs of a consumer and a service, 335 KB, takes 8 ms. A gateway needs 15 ms of one CPU to write that large one: 0.3% of a worker every 5 seconds.
- The costs of the plugin `pricing` leave at the same pace. A budget that stops the calls is therefore passed by the calls of one period.
- The rules that look for problems still run every 10 seconds.
- An older control plane shows a gateway as offline after 30 seconds, whatever its period: update it first.
