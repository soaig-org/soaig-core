# 0082. Keep the public demonstration in a repository of its own

## Context

This repository holds the public demonstration: its site, its sample API, its false traffic, the image `soaig-demo` and its tests. Nobody needs them to run Soaig. The CI builds, tests and scans this image for each pull request, and a release publishes it with the two others.

The demonstration only uses what everyone can use: the images of the gateway and of the control plane, and the Admin API.

## Decision

- The demonstration is to move to the repository `soaig-demo`, after version 0.12.0. This completes [0081](0081-minimal-core.md): what is not needed to run Soaig has no place here.
- The image keeps its name on Docker Hub, so that a demonstration already online continues to update itself.
- The new repository tests the demonstration each day on the branch `main` of this one.
- The image is published there, once the images of a version of Soaig are online.

## Consequences

- Until the move, nothing changes: the demonstration stays in `deploy/demo/`, with its checks.
- The pull requests of this repository will have one image less to build, test and scan.
- A change that breaks the demonstration will no longer be seen in its pull request, but on the next day.
- The demonstration will show a new version a little after its release.
