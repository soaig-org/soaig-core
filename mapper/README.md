# soaig-mapper

The engine of the plugin [`data-mapper`](../plugins/data-mapper): it runs filters in the language of [jq](https://jqlang.org/manual/) on JSON documents that the gateway gives it, on a Unix socket. It is written in Rust, on [jaq](https://github.com/01mf02/jaq). The reasons are in the decision [0042](../docs/adr/0042-data-mapper.md).

| File | Role |
| --- | --- |
| `src/filter.rs` | Compiles a filter, runs it, says where a mistake is |
| `src/json.rs` | Reads and writes documents, more strictly than jaq |
| `src/server.rs` | One process for each processor, which answer on the same socket |
| `src/watchdog.rs` | Ends a process whose filter takes too long |
| `src/preview.rs` | `soaig-mapper preview`, with which the control plane checks a filter |

## What a filter cannot do

A process runs one filter at a time. When a filter loops, needs more than 256 MiB or goes too deep, its process ends, only its own request fails, and another process takes its place. It leaves no core dump, which would hold the document of a client.

A filter does not read files, the environment or other documents: `env`, `$ENV`, `input`, `inputs`, `debug`, `stderr`, `halt`, `import` and `include` do not exist.

## Differences with jq

- A filter gives exactly one result.
- An integer keeps all its digits up to 128 bits. Beyond, and for the other numbers, 17 digits are kept.
- A document has at most 128 levels.
- jaq lists [its own differences](https://github.com/01mf02/jaq#differences-between-jq-and-jaq).

## Work on it

`./start.sh test mapper` runs everything in Docker. Without it, with Rust:

```bash
cd mapper
cargo test
echo '{"filter": ".a", "input": "{\"a\": 1}"}' | cargo run -- preview
```
