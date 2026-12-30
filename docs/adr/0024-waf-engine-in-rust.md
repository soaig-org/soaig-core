# 0024. Run the rules of OWASP with an engine in Rust

Replaces the choice of Coraza in [0016](0016-waf.md). The rest of that decision stays: a process of its own, the rules of OWASP, the settings of each route, the modes and the limits.

## Context

With the plugin `waf`, a gateway on one processor went from about 69,000 to 3,157 requests per second, and to 274 with ten JSON objects in the body. Most of the time went to the engine, Coraza, and not to one part of it: regular expressions took a fifth of it for a request without body, and nearly all of it for a long text.

Three ways were measured: Coraza with other settings of the Go compiler and of its memory, Coraza with the regular expressions of Rust, and zentinel-modsec, an engine in Rust that reads the same rules. On the same machine as above, `bench/waf.sh` gave 12,081 requests per second with zentinel-modsec, and 3,128 with ten JSON objects.

## Decision

- `soaig-waf` is a program in Rust, in [`plugins/waf/source/`](https://github.com/soaig-org/soaig-marketplace/tree/main/plugins/waf/source), on the library zentinel-modsec. It answers the same messages on the same socket: the plugin, its configuration and the portal do not change.
- The engine starts with the first configuration that uses the plugin, and runs until the gateway stops. The plugin writes in a pipe that the entrypoint reads. Without the plugin, the engine took 8 MB of memory for nothing.
- An engine of our own was not written. The library has 35,000 lines, and attackers look for the differences between an engine and the one that the rules were made for.
- The version of the library is fixed. The tests send it the 4,575 requests published with the rules, and compare its answers with what these tests expect and with Coraza. Each difference is listed with its reason. An update that adds one fails.
- Coraza stays in the tests only. It is in no program that we publish.
- The rules of OWASP still come from the Go module that Coraza uses, so that both read the same version.
- The rules of the administrators keep the syntax of Go. The engine translates it, and the control plane checks it as before. It also refuses an expression with more than 5,000 ranges of characters: a class such as `\pL` has hundreds of them, and repeated 500 times it takes 30 MB of memory in Rust.

## Consequences

- The project has a third language. It is limited to one folder, whose tests, linter and coverage run with `./start.sh test waf`.
- The library is young and has one publisher. If it stops, the socket lets another engine take its place, Coraza included.
- The library has no exception for a single request. The rules are compiled once for each set of exceptions, at its first request, which takes about a tenth of a second and up to 10 MB. The engine keeps 32 sets: a gateway with more of them in use compiles again and again, and has to share them between routes.
- The logs name the first field that a rule of OWASP matched, and not the next ones. An exception for this field shows the next one.
- An attribute of an XML document has the name of its path in the logs, such as `XML:/order/@id`. The exceptions written for Coraza, `XML:/*` and `XML://@*`, still work.
- A multipart body whose lines end without a carriage return, which the standard forbids, is refused as unreadable.
- A rule of an administrator on `REQUEST_BODY` now also sees the text of a JSON or XML body.
