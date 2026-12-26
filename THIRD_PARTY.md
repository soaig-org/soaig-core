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
| [OpenResty](https://openresty.org), with nginx, LuaJIT, PCRE2 and its Lua libraries | Gateway | BSD-2-Clause, BSD-3-Clause and MIT, in `/usr/local/openresty/COPYRIGHT` |
| [OpenSSL](https://www.openssl.org) 3 | Gateway | Apache-2.0 |
| [lua-resty-http](https://github.com/ledgetech/lua-resty-http) | Gateway | BSD-2-Clause |
| [OWASP CRS](https://github.com/coreruleset/coreruleset), rules of the plugin `waf` | Gateway | Apache-2.0 |
| `unicode.mapping` of [ModSecurity](https://github.com/owasp-modsecurity/ModSecurity) | Gateway | Apache-2.0 |
| [libinjection](https://github.com/libinjection/libinjection), ported to Rust in `zentinel-modsec` | Gateway | BSD-3-Clause |
| [user-country](https://github.com/sapics/ip-location-db), countries of the addresses | Gateway | PDDL-1.0, public domain |
| [Natural Earth](https://www.naturalearthdata.com), map of the portal | Control plane | Public domain |
| Standard libraries of [Go](https://go.dev) and [Rust](https://www.rust-lang.org), [musl](https://musl.libc.org) | Both | BSD-3-Clause, MIT OR Apache-2.0, MIT |
| [Distroless](https://github.com/GoogleContainerTools/distroless), certificates and time zones of Debian | Control plane | Apache-2.0, and the ones in `/usr/share/doc` |
| [PostgreSQL](https://www.postgresql.org), [gosu](https://github.com/tianon/gosu) | Demonstration | PostgreSQL, Apache-2.0 |

## Go: control plane, agent and soaigctl

| Module | License |
| --- | --- |
| github.com/coreos/go-oidc/v3/oidc | Apache-2.0 |
| github.com/go-jose/go-jose/v4 | Apache-2.0 |
| github.com/go-jose/go-jose/v4/json | BSD-3-Clause |
| github.com/jackc/pgpassfile | MIT |
| github.com/jackc/pgservicefile | MIT |
| github.com/jackc/pgx/v5 | MIT |
| github.com/jackc/puddle/v2 | MIT |
| github.com/mholt/acmez/v3 | Apache-2.0 |
| github.com/santhosh-tekuri/jsonschema/v6 | Apache-2.0 |
| go.yaml.in/yaml/v3 | MIT |
| golang.org/x/crypto/cryptobyte | BSD-3-Clause |
| golang.org/x/mod/semver | BSD-3-Clause |
| golang.org/x/net | BSD-3-Clause |
| golang.org/x/oauth2 | BSD-3-Clause |
| golang.org/x/sync/semaphore | BSD-3-Clause |
| golang.org/x/sys/unix | BSD-3-Clause |
| golang.org/x/text | BSD-3-Clause |
| google.golang.org/genproto/googleapis/rpc/status | Apache-2.0 |
| google.golang.org/grpc | Apache-2.0 |
| google.golang.org/protobuf | BSD-3-Clause |

## Rust: engine of the plugin waf

| Crate | License |
| --- | --- |
| aho-corasick | Unlicense OR MIT |
| anstream | MIT OR Apache-2.0 |
| anstyle | MIT OR Apache-2.0 |
| anstyle-parse | MIT OR Apache-2.0 |
| anstyle-query | MIT OR Apache-2.0 |
| base64 | MIT OR Apache-2.0 |
| bitflags | MIT OR Apache-2.0 |
| block-buffer | MIT OR Apache-2.0 |
| cfg-if | MIT OR Apache-2.0 |
| chrono | MIT OR Apache-2.0 |
| clap | MIT OR Apache-2.0 |
| clap_builder | MIT OR Apache-2.0 |
| clap_derive | MIT OR Apache-2.0 |
| clap_lex | MIT OR Apache-2.0 |
| colorchoice | MIT OR Apache-2.0 |
| cpufeatures | MIT OR Apache-2.0 |
| crypto-common | MIT OR Apache-2.0 |
| digest | MIT OR Apache-2.0 |
| equivalent | Apache-2.0 OR MIT |
| fastrand | Apache-2.0 OR MIT |
| generic-array | MIT |
| glob | MIT OR Apache-2.0 |
| hashbrown | MIT OR Apache-2.0 |
| heck | MIT OR Apache-2.0 |
| hex | MIT OR Apache-2.0 |
| html-escape | MIT |
| httparse | MIT OR Apache-2.0 |
| iana-time-zone | MIT OR Apache-2.0 |
| indexmap | Apache-2.0 OR MIT |
| ipnetwork | MIT OR Apache-2.0 |
| is_terminal_polyfill | MIT OR Apache-2.0 |
| itoa | MIT OR Apache-2.0 |
| lazy_static | MIT OR Apache-2.0 |
| libc | MIT OR Apache-2.0 |
| libmimalloc-sys | MIT |
| linux-raw-sys | Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT |
| log | MIT OR Apache-2.0 |
| matchers | MIT |
| md-5 | MIT OR Apache-2.0 |
| memchr | Unlicense OR MIT |
| mimalloc | MIT |
| nu-ansi-term | MIT |
| num-traits | MIT OR Apache-2.0 |
| once_cell | MIT OR Apache-2.0 |
| percent-encoding | MIT OR Apache-2.0 |
| phf | MIT |
| phf_generator | MIT |
| phf_macros | MIT |
| phf_shared | MIT |
| pin-project-lite | Apache-2.0 OR MIT |
| proc-macro2 | MIT OR Apache-2.0 |
| quick-xml | MIT |
| quote | MIT OR Apache-2.0 |
| regex | MIT OR Apache-2.0 |
| regex-automata | MIT OR Apache-2.0 |
| regex-syntax | MIT OR Apache-2.0 |
| rustix | Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT |
| serde | MIT OR Apache-2.0 |
| serde_core | MIT OR Apache-2.0 |
| serde_derive | MIT OR Apache-2.0 |
| serde_json | MIT OR Apache-2.0 |
| sha1 | MIT OR Apache-2.0 |
| sha2 | MIT OR Apache-2.0 |
| sharded-slab | MIT |
| siphasher | MIT OR Apache-2.0 |
| smallvec | MIT OR Apache-2.0 |
| strsim | MIT |
| syn | MIT OR Apache-2.0 |
| thiserror | MIT OR Apache-2.0 |
| thiserror-impl | MIT OR Apache-2.0 |
| thread_local | MIT OR Apache-2.0 |
| tracing | MIT |
| tracing-attributes | MIT |
| tracing-core | MIT |
| tracing-log | MIT |
| tracing-serde | MIT |
| tracing-subscriber | MIT |
| typenum | MIT OR Apache-2.0 |
| unicode-ident | (MIT OR Apache-2.0) AND Unicode-3.0 |
| utf8parse | Apache-2.0 OR MIT |
| zentinel-modsec | Apache-2.0 |
| zmij | MIT |

## Rust: engine of the plugin data-mapper

| Crate | License |
| --- | --- |
| aho-corasick | Unlicense OR MIT |
| base64 | MIT OR Apache-2.0 |
| bitflags | MIT OR Apache-2.0 |
| bstr | MIT OR Apache-2.0 |
| bytes | MIT |
| cap | MIT OR Apache-2.0 |
| dyn-clone | MIT OR Apache-2.0 |
| equivalent | Apache-2.0 OR MIT |
| foldhash | Zlib |
| hashbrown | MIT OR Apache-2.0 |
| hifijson | MIT |
| httparse | MIT OR Apache-2.0 |
| indexmap | Apache-2.0 OR MIT |
| itoa | MIT OR Apache-2.0 |
| jaq-core | MIT |
| jaq-json | MIT |
| jaq-std | MIT |
| jiff | Unlicense OR MIT |
| jiff-core | Unlicense OR MIT |
| libm | MIT |
| libmimalloc-sys | MIT |
| linux-raw-sys | Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT |
| log | MIT OR Apache-2.0 |
| memchr | Unlicense OR MIT |
| mimalloc | MIT |
| num-bigint | MIT OR Apache-2.0 |
| num-integer | MIT OR Apache-2.0 |
| num-traits | MIT OR Apache-2.0 |
| once_cell | MIT OR Apache-2.0 |
| proc-macro2 | MIT OR Apache-2.0 |
| quote | MIT OR Apache-2.0 |
| regex-automata | MIT OR Apache-2.0 |
| regex-bites | MIT OR Apache-2.0 |
| rustix | Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT |
| ryu | Apache-2.0 OR BSL-1.0 |
| self_cell | Apache-2.0 OR GPL-2.0-only |
| serde | MIT OR Apache-2.0 |
| serde_core | MIT OR Apache-2.0 |
| serde_derive | MIT OR Apache-2.0 |
| serde_json | MIT OR Apache-2.0 |
| syn | MIT OR Apache-2.0 |
| typed-arena | MIT |
| unicode-ident | (MIT OR Apache-2.0) AND Unicode-3.0 |
| urlencoding | MIT |
| zmij | MIT |

## JavaScript and fonts: portal

| Package | License |
| --- | --- |
| @fontsource-variable/geist | OFL-1.1 |
| @fontsource-variable/geist-mono | OFL-1.1 |
| @fontsource-variable/unbounded | OFL-1.1 |
| react | MIT |
| react-dom | MIT |
| scheduler | MIT |
| uqr | MIT |
| yaml | ISC |

## Alpine packages: image of the gateway

| Package | License |
| --- | --- |
| alpine-baselayout | GPL-2.0-only |
| alpine-baselayout-data | GPL-2.0-only |
| alpine-keys | MIT |
| alpine-release | MIT |
| aom-libs | BSD-2-Clause AND custom |
| apk-tools | GPL-2.0-only |
| brotli-libs | MIT |
| busybox | GPL-2.0-only |
| busybox-binsh | GPL-2.0-only |
| ca-certificates-bundle | MPL-2.0 AND MIT |
| fontconfig | MIT |
| freetype | FTL OR GPL-2.0-or-later |
| gd | GD |
| geoip | LGPL-2.1-or-later |
| libapk | GPL-2.0-only |
| libavif | BSD-2-Clause |
| libbsd | BSD-3-Clause |
| libbz2 | bzip2-1.0.6 |
| libcrypto3 | Apache-2.0 |
| libdav1d | BSD-2-Clause |
| libexpat | MIT |
| libgcc | GPL-2.0-or-later AND LGPL-2.1-or-later |
| libgd | GD |
| libice | X11 |
| libjpeg-turbo | BSD-3-Clause AND IJG AND Zlib |
| libmd | BSD-3-Clause AND BSD-2-Clause AND ISC AND Beerware AND Public Domain |
| libpng | Libpng |
| libsharpyuv | BSD-3-Clause |
| libsm | MIT |
| libssl3 | Apache-2.0 |
| libstdc++ | GPL-2.0-or-later AND LGPL-2.1-or-later |
| libuuid | BSD-3-Clause |
| libwebp | BSD-3-Clause |
| libx11 | X11 |
| libxau | MIT |
| libxcb | MIT |
| libxdmcp | MIT |
| libxext | MIT |
| libxml2 | MIT |
| libxpm | X11 |
| libxslt | X11 |
| libxt | MIT |
| libyuv | BSD-3-Clause |
| musl | MIT |
| musl-utils | MIT AND BSD-2-Clause AND GPL-2.0-or-later |
| scanelf | GPL-2.0-only |
| ssl_client | GPL-2.0-only |
| tiff | libtiff |
| tzdata | Public-Domain |
| xz-libs | GPL-2.0-or-later AND 0BSD AND Public-Domain AND LGPL-2.1-or-later |
| zlib | Zlib |
| zstd-libs | BSD-3-Clause OR GPL-2.0-or-later |

## Alpine packages: image of the demonstration

| Package | License |
| --- | --- |
| alpine-baselayout | GPL-2.0-only |
| alpine-baselayout-data | GPL-2.0-only |
| alpine-keys | MIT |
| alpine-release | MIT |
| apk-tools | GPL-2.0-only |
| bash | GPL-3.0-or-later |
| busybox | GPL-2.0-only |
| busybox-binsh | GPL-2.0-only |
| ca-certificates-bundle | MPL-2.0 AND MIT |
| gdbm | GPL-3.0-or-later |
| icu-data-full | ICU |
| icu-libs | ICU |
| keyutils-libs | GPL-2.0-or-later AND LGPL-2.0-or-later |
| krb5-conf | MIT |
| krb5-libs | MIT |
| libapk | GPL-2.0-only |
| libcom_err | GPL-2.0-or-later AND LGPL-2.0-or-later AND BSD-3-Clause AND MIT |
| libcrypto3 | Apache-2.0 |
| libedit | BSD-3-Clause |
| libffi | MIT |
| libgcc | GPL-2.0-or-later AND LGPL-2.1-or-later |
| libldap | OLDAP-2.8 |
| libncursesw | X11 |
| libsasl | BSD-3-Clause-Attribution AND BSD-4-Clause |
| libssl3 | Apache-2.0 |
| libstdc++ | GPL-2.0-or-later AND LGPL-2.1-or-later |
| libuuid | BSD-3-Clause |
| libverto | MIT |
| libxml2 | MIT |
| libxslt | X11 |
| llvm22-libs | Apache-2.0 |
| lz4-libs | BSD-2-Clause AND GPL-2.0-or-later |
| musl | MIT |
| musl-utils | MIT AND BSD-2-Clause AND GPL-2.0-or-later |
| ncurses-terminfo-base | X11 |
| nss_wrapper | BSD-3-Clause |
| readline | GPL-3.0-or-later |
| scanelf | GPL-2.0-only |
| ssl_client | GPL-2.0-only |
| tzdata | Public-Domain |
| xz-libs | GPL-2.0-or-later AND 0BSD AND Public-Domain AND LGPL-2.1-or-later |
| zlib | Zlib |
| zstd | BSD-3-Clause OR GPL-2.0-or-later |
| zstd-libs | BSD-3-Clause OR GPL-2.0-or-later |

## Tools that Soaig does not distribute

They build and test it. Their licenses do not reach what they produce.

| Go modules of the comparison with Coraza | License |
| --- | --- |
| github.com/corazawaf/coraza-coreruleset/v4 | Apache-2.0 |
| github.com/corazawaf/coraza/v3 | Apache-2.0 |
| github.com/corazawaf/libinjection-go | BSD-3-Clause |
| github.com/goccy/go-json | MIT |
| github.com/goccy/go-yaml | MIT |
| github.com/gotnospirit/makeplural/plural | BSD-2-Clause |
| github.com/gotnospirit/messageformat | BSD-2-Clause |
| github.com/kaptinlin/go-i18n | MIT |
| github.com/kaptinlin/jsonschema | MIT |
| github.com/petar-dambovaliev/aho-corasick | MIT |
| github.com/tidwall/gjson | MIT |
| github.com/tidwall/match | MIT |
| github.com/tidwall/pretty | MIT |
| github.com/valllabh/ocsf-schema-golang/ocsf/v1_2_0 | Apache-2.0 |
| golang.org/x/net/html | BSD-3-Clause |
| golang.org/x/sync/singleflight | BSD-3-Clause |
| rsc.io/binaryregexp | BSD-3-Clause |

| Packages that build and test the portal | License |
| --- | --- |
| @playwright/test, aria-query, detect-libc, expect-type, playwright, playwright-core, typescript, xml-name-validator | Apache-2.0 |
| entities, webidl-conversions | BSD-2-Clause |
| source-map-js, tough-cookie | BSD-3-Clause |
| lru-cache | BlueOak-1.0.0 |
| picocolors, saxes | ISC |
| @babel/code-frame, @babel/helper-string-parser, @babel/helper-validator-identifier, @babel/parser, @babel/runtime, @babel/types, @bcoe/v8-coverage, @exodus/bytes, @jridgewell/resolve-uri, @jridgewell/sourcemap-codec, @jridgewell/trace-mapping, @oxc-project/types, @rolldown/binding-wasm32-wasi, @rolldown/pluginutils, @testing-library/dom, @testing-library/react, @testing-library/user-event, @types/aria-query, @types/chai, @types/deep-eql, @types/estree, @types/node, @types/react, @types/react-dom, @vitejs/plugin-react, @vitest/coverage-v8, @vitest/istanbul-lib-coverage, @vitest/istanbul-lib-report, @vitest/mocker, @vitest/spy, ansi-regex, ansi-styles, assertion-error, ast-v8-to-istanbul, bcp-47, bcp-47-match, chai, character-entities, csstype, data-urls, decimal.js, dequal, dom-accessibility-api, es-module-lexer, estree-walker, fdir, html-encoding-sniffer, is-alphabetical, is-alphanumerical, is-decimal, is-potential-custom-element-name, js-tokens, jsdom, lefthook, lz-string, magic-string, magicast, nanoid, obug, parse5, parse5-parser-stream, picomatch, postcss, pretty-format, punycode, react-is, rolldown, std-env, tinybench, tinyexec, tinyglobby, tinyrainbow, tldts, tldts-core, tr46, undici, undici-types, vite, vitest, w3c-xmlserializer, whatwg-mimetype, whatwg-url, why-is-node-running, xmlchars | MIT |
| @biomejs/biome | MIT OR Apache-2.0 |
| @axe-core/playwright, axe-core, lightningcss | MPL-2.0 |

| Other tools and containers of soaig-core and of the portal | License |
| --- | --- |
| Trivy, cosign, Prometheus, Scorecard, the actions of Docker, go-licenses, Keycloak | Apache-2.0 |
| gitleaks, lefthook, zizmor, luacheck, busted, luacov, cargo-auditable, cargo-llvm-cov, CodeQL action, the actions of GitHub | MIT |
| Valkey, govulncheck | BSD-3-Clause |
| wrk | Apache-2.0, modified |
| golangci-lint, ShellCheck | GPL-3.0 |
| Grafana | AGPL-3.0 |

## Website: soaig-docs

What [soaig.org](https://soaig.org) serves:

| Part | License |
| --- | --- |
| [Material for MkDocs](https://github.com/squidfunk/mkdocs-material), its scripts and its styles | MIT |
| [Material Design Icons](https://github.com/Templarian/MaterialDesign) | Apache-2.0 |
| [Font Awesome Free](https://fontawesome.com/license/free), logos of GitHub, Docker and Discord. The pages keep its notice | CC-BY-4.0 |
| [Saira](https://github.com/Omnibus-Type/Saira), font | OFL-1.1 |

What builds and checks it:

| Python packages | License |
| --- | --- |
| mkdocs-material, mkdocs-static-i18n, mkdocs-get-deps, mkdocs-material-extensions, pymdown-extensions, backrefs, charset-normalizer, iniconfig, lefthook, mergedeep, paginate, platformdirs, pluggy, pytest, pytest-cov, PyYAML, pyyaml_env_tag, ruff, rumdl, urllib3 | MIT |
| babel, click, colorama, idna, Jinja2, Markdown, MarkupSafe, python-dateutil | BSD-3-Clause |
| mkdocs, Pygments | BSD-2-Clause |
| coverage, ghp-import, requests, tzdata, watchdog | Apache-2.0 |
| packaging | Apache-2.0 OR BSD-2-Clause |
| certifi, pathspec | MPL-2.0 |
| yamllint | GPL-3.0-or-later |

The plugin template needs Docker only. The marketplace checks its catalog with check-jsonschema (Apache-2.0).
