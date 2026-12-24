# 0038. Install plugins from signed packages, on GitHub

## Context

A gateway must stay light, and most of the plugins serve only some of its users. Some are heavy or change at their own pace, such as the rules of OWASP and the countries of the addresses. They leave the image for [soaig-marketplace](https://github.com/soaig-org/soaig-marketplace), which also lists the plugins of others.

A plugin runs in the gateway and sees all the traffic. Installing one means running the code of someone.

## Decision

- The marketplace is a Git repository with a catalog, `marketplace.json`. There is no server and no registry to run.
- The catalog names the commit of the source of each version, and the SHA-256 of its archive. The commit alone is not enough: a compiled program is not in Git, and GitHub may compress an archive of the source in another way.
- Each archive has an Ed25519 signature, which covers the name, the version and the platform too. The snapshots already use this algorithm: it needs no dependency.
- The range of versions in `plugin.yaml` is enforced at the installation. A development version counts as the one that it prepares.
- An archive holds files and folders only, under the name of its plugin. Its size and its number of files are limited, once the signature is good.
- An installed plugin replaces the one with the same name in the image, so that a plugin can move to the marketplace before it leaves the image. The packages of these plugins need the first version that knows this rule, 0.6.0.
- It also replaces a newer one: an update of the image does not change the version that someone chose to install. The gateway writes a warning when it starts, so that nobody misses a fix without knowing it.
- A gateway never downloads a plugin when it starts: GitHub would become necessary to serve requests.
- Without access to the Internet, a folder with the catalog and the archives takes the place of the address. The checks are the same.

## Consequences

- `soaigctl plugin install` serves the standalone gateway, in an image made from ours or in a volume. With a control plane, see [0046](0046-installed-plugins.md).
- `soaigctl` warns before it installs a plugin whose source is out of the organization `soaig-org`: Soaig is not responsible for its code. The warning informs, only the key protects.
- The public key of the official marketplace is in the programs. Another marketplace needs its own, given by the operator.
- Whoever holds the private key can run code in every gateway that trusts it. It only lives in the environment of the repository that publishes, behind an approval.
- The signature does not cover `withdrawn` nor the list of versions: whoever changes the catalog can hide a version, or offer an old one that was signed.
