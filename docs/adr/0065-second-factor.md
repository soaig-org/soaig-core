# 0065. Let an administrator require a second factor

## Context

A password that leaks opens the Admin API, and with it every gateway ([0008](0008-users-and-roles.md)). Companies often forbid an administration that only a password protects. The people of an identity provider ([0010](0010-openid-connect.md)) already have the second factor of this provider, the others have nothing.

## Decision

- An administrator chooses what is accepted after the password, for the whole control plane: a code of an authenticator application, a code sent by email, or both. Nothing is required by default, except in the new installations since [0098](0098-safe-defaults.md). What is accepted is also required: there is no optional second factor.
- The application follows TOTP (RFC 6238) with SHA-1, six digits and thirty seconds, the only settings that all of them know. The standard library of Go is enough. The code before and the one after are accepted, and each one works once.
- A right password then answers 202, with a challenge that lasts ten minutes. The challenge and the code together open the session.
- Someone who has an application must use it. Without one, they receive an email. They only add an application with the password alone when there is no email to tell who they are. Otherwise a stolen password would be enough to add one, and the email would protect nothing.
- An application brings ten recovery codes, each one for one sign in. To replace the application, a person who is signed in gives their password again.
- The secret of an application must be read to check a code, so it is encrypted with `encryption.key`, like the private keys ([0052](0052-certificates-of-workspaces.md)), and bound to its user. The recovery codes are random enough for a simple hash. The hash of an emailed code also covers its challenge, which the database does not hold.
- Wrong codes are counted for each user in the database, across the sign ins and the instances. After five in a row, the user waits a minute, then twice as long each time, an hour at most. A SIEM receives each refused code ([0063](0063-events-for-a-siem.md)).
- An administrator removes the application that somebody lost. The command `admin-link` ([0061](0061-first-administrator.md)) does it too, and opens its session without second factor: who runs it holds the machine. So does the link of a sign-up ([0058](0058-self-service-sign-up.md)) when an email is what is required.
- The tokens and `SOAIG_ADMIN_TOKEN` need no second factor: a script cannot answer. A token cannot change the application of its user.
- Any change of what is required closes the sessions of the people who have a password, except the one that makes the change.

## Consequences

- A script that signed in with a password stops working once a second factor is required. It should use a token.
- When only the application is accepted, the first one who signs in with the password adds theirs. After such a change, people should sign in soon.
- A user without address cannot sign in when only the email is accepted. The API tells how many there are, and refuses this choice from an administrator who has no address.
- If the server for the emails or `encryption.key` goes away, what depended on it stops opening the door. The password alone never replaces it.
- A code is in the database in clear while its email waits for the server.
- An email protects less than an application: it only moves the trust to the mailbox. No code by SMS: it needs a paid service, and is easier to steal. Passkeys may come later, as another method.
- Who knows the password of a user can make them wait an hour with wrong codes. An administrator who changes the password and removes the application ends it.
