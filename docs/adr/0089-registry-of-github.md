# 0089. Publish the images on the registry of GitHub

## Context

Until version 0.11.0, the images are on Docker Hub, in the personal account of a maintainer. The workflows need a token of this account, kept as a secret in each repository that publishes. Nothing in the name of an image says that it comes from the organization, and Docker Hub limits how many images a person without an account can pull.

The code, the releases and the workflows are already on GitHub.

## Decision

- From version 0.12.0, the images are `ghcr.io/soaig-org/soaig-gateway` and `ghcr.io/soaig-org/soaig-control-plane`, with the same tags as before: `X.Y.Z`, `X.Y` and `latest`.
- The other repositories do the same: the demonstration becomes `ghcr.io/soaig-org/soaig-demo`, and the Helm chart `ghcr.io/soaig-org/charts/soaig`.
- The workflow publishes with its own token, which only lives as long as the job. The approval of the environment `release` stays.
- Docker Hub gets no new version. What is there stays there.

## Consequences

- There is no more secret to keep and to renew to publish an image.
- Who follows `latest` on Docker Hub stays on 0.11.0, and must change the name of the image to get the next versions.
- GitHub only serves an image to everyone when its package is public. This is to check after the first publication: the daily scan has no account, and fails otherwise.
- The registry does not give the number of downloads in its API.
