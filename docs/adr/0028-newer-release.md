# 0028. Ask GitHub once a day whether a newer release exists

## Context

Whoever runs Soaig only learns of a new version by looking for it, and may miss a security fix. Record 0017 decided that the control plane never asks another server. That point is replaced here, and the rest of 0017 stays.

## Decision

- The control plane asks the public API of GitHub for the last release, when it starts and then once a day. `SOAIG_UPDATE_CHECK=off` turns this off. It is on by default, because a person who does not know the setting is the one to warn.
- The request carries the name of the product and nothing of the installation, not even its version. The comparison is made here.
- The browsers ask nothing: the portal reads `newer_release` in the answer that already gives it the version of the control plane.
- The answer of GitHub only gives a version number. The address of the release notes is built here, so that no link comes from outside.
- A development version and a pre-release ask nothing. GitHub never gives a draft or a pre-release as the last release.
- After a failure, the next attempt is an hour later. The log says it once, until an attempt succeeds. Nothing waits for the answer.

## Consequences

- GitHub sees the public address of the control plane once a day.
- A network without access to the Internet has one line in its log, and 24 attempts a day that fail.
- Every instance of the control plane asks for itself.
- A release appears in the portal up to a day after its publication.
- The portal remembers in the browser that a person closed the announcement of a version. It comes back in another browser, and for the next version.
