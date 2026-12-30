# 0085. Move the other plugins to the marketplace, with their code

## Context

[0081](0081-minimal-core.md) names the 14 plugins that stay in the image, and says that the 23 others are to leave. [0083](0083-missing-plugins.md) lets an administrator install the ones that an update takes away, and [0084](0084-filters-of-a-package.md) cuts the last link between the control plane and the engine of `data-mapper`. Nothing holds them here anymore.

Leaving only the image would keep their code, two engines in Rust and their tests in this repository, although a plugin of the marketplace has its own versions.

## Decision

- Version 0.12.0 does not have the 23 plugins in the image of the gateway, nor their engines, the rules of OWASP and the countries.
- Their code, the one of `compression`, the engines and their tests are in [soaig-marketplace](https://github.com/soaig-org/soaig-marketplace). It tests them with the SDK and the stack of this repository, at a commit that it names.
- The packages that are already published still name the commit of this repository that they come from. They do not change.
- This repository keeps what several plugins use, in the SDK, and what the control plane does with their reports.
- It tests this with stand-ins: small plugins that name services, have paths, have a price or run a program. They are never in an image.
- The image of the gateway has 20 MB at most, instead of 27.

## Consequences

- An update to 0.12.0 with one of these plugins needs its installation, see [0083](0083-missing-plugins.md). Until then, the gateway keeps its previous configuration, or refuses to serve without it.
- A gateway without control plane needs their folders in `/etc/soaig/plugins`, from `soaigctl plugin download`.
- The chaos tests no longer run the engines of `waf` and of `data-mapper`, but a stand-in with the same way to start, to crash and to come back.
- A change of the SDK is only tried on the plugins of the marketplace once that repository names its commit.
- THIRD_PARTY.md no longer lists the crates of the engines. Their packages hold their licenses.
