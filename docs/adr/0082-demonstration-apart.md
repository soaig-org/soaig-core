# 0082. Keep the public demonstration in a repository of its own

## Context

This repository held the public demonstration: its site, its sample API, its false traffic, the image `soaig-demo` and its tests. Nobody needs them to run Soaig. The CI built, tested and scanned this image for each pull request, and a release published it with the two others.

The demonstration only uses what everyone can use: the images of the gateway and of the control plane, and the Admin API.

## Decision

- The demonstration is in the repository [soaig-demo](https://github.com/soaig-org/soaig-demo). Version 0.12.0 is the first one that this repository releases without it. This completes [0081](0081-minimal-core.md): what is not needed to run Soaig has no place here.
- The image keeps its name on Docker Hub, so that a demonstration already online continues to update itself.
- The new repository tests the demonstration each day on the branch `main` of this one.
- The image is published there, once the images of a version of Soaig are online.

## Consequences

- The pull requests of this repository have one image less to build, test and scan.
- A change that breaks the demonstration is no longer seen in its pull request, but on the next day.
- The demonstration shows a new version a little after its release.
