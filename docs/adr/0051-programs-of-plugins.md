# 0051. Let a plugin bring the program that it runs

## Context

`waf` and `data-mapper` compute in a process beside nginx, see [0016](0016-waf.md) and [0042](0042-data-mapper.md). The entrypoint of the gateway knew both of them, and their programs were only in the image. A package of the marketplace could not hold these plugins, and an update of the rules of OWASP needed a new image.

## Decision

- A plugin that needs a program has an executable file, `engine`, in its folder. The gateway calls it with one argument, the Unix socket where it must answer. It may be the program, or a script that starts it.
- A package holds the program for its platform, with the texts of the licenses of what is linked in it. The stages `package-waf` and `package-data-mapper` of the image of the gateway make the folder of such a package.
- The plugin calls `soaig.start_engine` in `prepare`, with its handler, and receives the path of the socket. The name and the version of the plugin are in this path, with a hash of its folder: two versions never share a socket, nor do a package and the image that hold the same one.
- Once a configuration is known to be good, the gateway gives the list of the programs that it needs to `soaig-engines`, a shell script beside nginx. It starts the missing ones, and starts again the ones that end. A configuration that is refused starts nothing.
- It stops the ones that the list does not name after 30 seconds without a new configuration. Until then, the workers change configuration and end their requests.
- The control plane keeps `soaig-mapper` in its image, to check the filters. It runs no program of a package.

## Consequences

- A plugin that nobody uses any more gives its memory back. Before, its process stayed until the gateway stopped.
- During an update, both versions of a program run for about 30 seconds.
- `soaig.start_engine` changes: a plugin written for an older version that calls it must be updated. The packages of `waf` and `data-mapper` need Soaig 0.7.0.
- A program has the rights of the gateway. The signature of its package is what protects from another one, as it does for the Lua code.
- A gateway whose volume `/var/lib/soaig` is mounted with `noexec` cannot run the program of a package. The ones of the image are not concerned.
