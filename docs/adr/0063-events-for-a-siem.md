# 0063. Send the security events to a SIEM from the gateways and from the control plane

## Context

A security team watches everything it is responsible for in one product, a SIEM such as Splunk, Elastic or Datadog. Soaig has a page Security and alerts by email, and should not become such a product.

The attacks pass through the gateways. The sign-ins, the changes and the problems are only known by the control plane. Neither should depend on the other: the gateways serve without the control plane.

## Decision

- Soaig sends events, and does not analyze them. They are in the format OCSF, version 1.4.0, which several products read.
- Two independent ways, both off by default. The plugin `siem` sends the attacks and the refused accesses from the gateways. The control plane sends the rest, when `SOAIG_SIEM_URL` is set.
- Both use the formats of [ADR 0056](0056-formats-of-receivers.md).
- The gateways keep what waits in memory, and count what they lose. The control plane reads the audit log and the problems from the database, after a cursor that only moves once the SIEM accepted them. Successful sign-ins wait in a table. All wait seven days at most.
- Failed sign-ins wait in memory, 1,000 at most: a stranger must not fill the database.
- One instance of the control plane sends at a time. It holds a transaction meanwhile, for ten seconds at most by request.
- An event never holds a body, a header, a query parameter, a key, nor the content of a change. The name typed by someone who fails to sign in is only sent when a user has it: people type their password in the wrong field.

## Consequences

- An event may arrive twice, when the control plane stops between the answer of the SIEM and the database. It has the same `metadata.uid`.
- A SIEM that refuses an event for ever blocks the next ones for seven days. The logs of the control plane say so.
- An instance that stops loses the failed sign-ins that it had not sent.
- Nothing from before the first start with a SIEM is sent.
- Reading the audit log makes its writers wait for those that have begun, two seconds at most: an entry gets its number before the others can see it.
