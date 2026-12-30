# soaig-waf

The engine of the plugin [`waf`](../plugins/waf): it runs the rules of OWASP and the ones of the administrator on the requests that the gateway gives it, on a Unix socket. It is written in Rust, on [zentinel-modsec](https://crates.io/crates/zentinel-modsec). The reasons are in the decisions [0016](../docs/adr/0016-waf.md) and [0024](../docs/adr/0024-waf-engine-in-rust.md).

| File | Role |
| --- | --- |
| `src/server.rs` | Reads the socket, and shares the connections between one thread for each processor |
| `src/engine.rs` | Compiles the rules, inspects a request, writes the verdict |
| `src/rules.rs`, `src/condition.rs`, `src/pattern.rs`, `src/field.rs` | Rules of the administrator, their conditions, their expressions and their fields |
| `src/limits.rs` | What is too long to be read, or is not a document |
| `rules.conf` | Choices made for the rules of OWASP |
| `rules.sh` | Copies these rules from the Go module |
| `reference/` | Writes the requests of the tests of OWASP, with the answers of Coraza |
| `unicode.mapping` | Table of ModSecurity, under the Apache 2.0 license |

## Work on it

`./start.sh test waf` runs everything in Docker. Without it, on Linux with Go and Rust:

```bash
waf/rules.sh waf/crs
go -C waf/reference run . > waf/reference.jsonl
cd waf
cargo test --release
cargo run --release -- /tmp/waf.sock crs
```

[`waf.sh`](https://github.com/soaig-org/soaig-bench/blob/main/waf.sh), in soaig-bench, measures what the plugin adds to a request.

## Update zentinel-modsec or the rules

Change the version, then run the tests. `tests/reference.rs` lists the requests that give another result than the tests of OWASP expect, or another status than Coraza. When one appears, find out why before you add it: an attack that is no longer found is a reason not to update.
