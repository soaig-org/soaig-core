# 0084. Check the filters of data-mapper with the program of its package

## Context

[0042](0042-data-mapper.md) puts `soaig-mapper` in the image of the control plane, which checks each filter before it accepts a configuration. The plugin and its engine are to leave the image, see [0081](0081-minimal-core.md). Without this check, a mistake in a filter would only show in production, as an error on each request of the route.

Another engine of jq, in Go, would be one more dependency, and would not accept the same filters as the gateways.

## Decision

- The control plane checks and tries the filters with the program of the installed package, for its own platform. It is the one that the gateways run.
- It checks the signature of the package each time that it reads it from the database, not only when it installs it. Whoever writes in the database cannot run code in the control plane.
- The program stays in memory, where Linux can start it: the control plane has no folder where a program can run.
- As before, it runs without environment, for a second and with 64 MiB at most.
- `soaigctl` does the same with the folder of `SOAIG_PLUGINS_DIR`.

## Consequences

- Without the plugin, `POST /v1/filters/preview` answers 503.
- A control plane that knows none of the keys that signed the package accepts any filter. The gateways refuse such a package.
- A kernel that forbids programs in memory, with `vm.memfd_noexec=2`, refuses the installation of the plugin.
