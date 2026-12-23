# soaig-waf in Rust, a prototype

The same service as [`soaig-waf`](..), on the engine [zentinel-modsec](https://crates.io/crates/zentinel-modsec) in place of
Coraza. It answers the same messages on the same socket, with the same rules of OWASP, so the plugin `waf` does not know which
one runs. It exists to compare the two engines. The gateway uses the Go version unless `SOAIG_WAF_ENGINE=rust` is set.

```bash
./rules.sh crs                    # rules of OWASP, from the Go module
cargo test --release
cargo run --release -- /tmp/waf.sock crs
WAF_ENGINE=rust ../../bench/waf.sh    # what it adds to a request, with the image of the gateway
```

## What is different from Coraza

- An exception cannot be given with a request: the rules are compiled once for each set of exceptions, at its first request.
  The last 32 sets stay in memory.
- The answer names the first field that a rule matched, not the others.
- A value of an XML document has the name of its path, `XML:/order/@id`, and not `XML:/*`. An exception takes both.
- `^` and `$` match at each line in the rules of OWASP: rule 932340 finds a little more.
- A multipart body whose lines end without a carriage return is refused with 400.
- A rule of the administrator on `REQUEST_BODY` also sees the text of a JSON or XML body.
- The version of zentinel-modsec is fixed. The project is young and has one publisher: compare its answers with those of
  Coraza before each update.

`unicode.mapping` comes from ModSecurity, under the Apache 2.0 license.
