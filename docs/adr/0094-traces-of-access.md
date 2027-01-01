# 0094. Log the sign-ins, and let the installation choose how long the audit log is kept

## Context

Without a SIEM ([0063](0063-events-for-a-siem.md)), nothing said who signed in: the log of the control plane had the address and the status of a request, without a name. The audit log grew forever, with the names of the people, while many organizations have to keep such traces for a time that they choose, and no longer.

## Decision

- The control plane logs each sign-in, `sign in`, and each one that fails, `sign in refused`, with the user, the method, the address of the client and the reason. It does so with or without a SIEM.
- The name that somebody typed is only in the log when a user has it, as in the events of the SIEM.
- `SOAIG_AUDIT_RETENTION_DAYS` deletes the older entries of the audit log once a day. Without it, nothing is deleted, as before. [0098](0098-safe-defaults.md) gives it a default in the new installations.
- Seven days are the minimum: an entry may wait for a SIEM that long.
- A SIEM in HTTP still works, as it may be on the same machine, and the log warns at each start.

## Consequences

- The log of the control plane holds names and addresses of people. Whoever keeps it decides for how long.
- A deleted entry does not come back when the setting changes. The number of deleted entries is in the log.
