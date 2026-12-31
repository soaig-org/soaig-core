# 0093. Ask administrators for longer passwords, refuse the easy ones, and hash with Argon2id

## Context

Every password had 12 characters at least, whoever used it, and `Password1234` was one. An administrator opens every workspace, and a stolen database gives time to try the common passwords. The hash was PBKDF2, which is cheap for a graphics card because it needs no memory.

## Decision

- The password of an administrator has 15 characters at least. The others keep 12.
- A password that is mostly made of common words, of the names of its user, of rows of a keyboard, of sequences or of repetitions is refused. What is left must have 8 characters. The list of words is short, and ours: a phrase of a few words passes.
- The control plane never asks another service whether a password leaked, and does not carry a list of millions of them.
- A password is hashed with Argon2id: 19 MiB of memory, two passes, one thread, the settings that the OWASP recommends. The code comes from `golang.org/x/crypto`.
- A former hash still works. The first right password replaces it, without closing the sessions.
- A check always computes both algorithms. Otherwise its duration would tell which names exist, as long as some hashes are former ones.

## Consequences

- The rules count when a password is chosen. The existing ones keep working, short or easy, and so does the one of a user who becomes an administrator without a new password.
- A version before 0.13.0 does not read the new hashes. During an update, or after a return to such a version, who signed in or changed their password with 0.13.0 is refused by the former version. `soaig-control-plane admin-link` lets an administrator in, who then gives new passwords.
- A check needs 19 MiB for a moment. The number of checks at the same time was already limited to half of the processors.
- The list finds the passwords that everybody tries first, not every weak one. The limit of attempts and the second factor ([0065](0065-second-factor.md)) stay the main protections.
