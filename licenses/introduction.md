# Third-party software

<!-- Written by licenses/list.sh. The text comes from licenses/introduction.md and licenses/tools.md. -->

Soaig is under the [Apache 2.0 license](LICENSE). This file lists what it is made of, with the license of each part.

- **Linked in the programs of Soaig, or loaded by them**: only permissive licenses, which allow a program under Apache 2.0. CI refuses a license that is not in [`licenses/allowed.txt`](licenses/allowed.txt). When there is a choice, such as `Apache-2.0 OR GPL-2.0-only`, Soaig takes the permissive one.
- **Next to them in the images**: the packages of Alpine and Debian, some under the GPL, the LGPL or the MPL. They are separate programs and libraries, that Soaig does not change and does not link. They keep their own license, and each distribution publishes their sources.
- **Tools**: they build and test Soaig, and nobody receives them with it.

The texts of the licenses are in the images, in `/usr/share/licenses/soaig`, and in `soaigctl-licenses.txt` next to each version of `soaigctl`. The portal serves its own in `/portal/licenses.md`.

## Files and libraries added to the images

| Part | Where | License |
| --- | --- | --- |
| [OpenResty](https://openresty.org), with nginx, LuaJIT, PCRE2 and its Lua libraries | Gateway | BSD-2-Clause, BSD-3-Clause and MIT, in `/usr/local/openresty/COPYRIGHT` and `openresty.txt` |
| [OpenSSL](https://www.openssl.org) 3 | Gateway | Apache-2.0 |
| [lua-resty-http](https://github.com/ledgetech/lua-resty-http) | Gateway | BSD-2-Clause |
| [OWASP CRS](https://github.com/coreruleset/coreruleset), rules of the plugin `waf` | Gateway | Apache-2.0 |
| `unicode.mapping` of [ModSecurity](https://github.com/owasp-modsecurity/ModSecurity) | Gateway | Apache-2.0 |
| [libinjection](https://github.com/libinjection/libinjection), ported to Rust in `zentinel-modsec` | Gateway | BSD-3-Clause |
| [user-country](https://github.com/sapics/ip-location-db), countries of the addresses | Gateway | PDDL-1.0, public domain |
| [Brotli](https://github.com/google/brotli) | Package of the plugin `compression` | MIT |
| [Zstandard](https://github.com/facebook/zstd) | Package of the plugin `compression` | BSD-3-Clause |
| [Natural Earth](https://www.naturalearthdata.com), map of the portal | Control plane | Public domain |
| Standard libraries of [Go](https://go.dev) and [Rust](https://www.rust-lang.org), [musl](https://musl.libc.org) | Both | BSD-3-Clause, MIT OR Apache-2.0, MIT |
| [Distroless](https://github.com/GoogleContainerTools/distroless), certificates and time zones of Debian | Control plane | Apache-2.0, and the ones in `/usr/share/doc` |
| [PostgreSQL](https://www.postgresql.org), [gosu](https://github.com/tianon/gosu) | Demonstration | PostgreSQL, Apache-2.0 |
