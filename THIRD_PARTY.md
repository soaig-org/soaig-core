# Third-party software

<!-- Written by licenses/list.sh. The text comes from licenses/introduction.md and licenses/tools.md. -->

Soaig is under the [Apache 2.0 license](LICENSE). This file lists what it is made of, with the license of each part.

- **Linked in the programs of Soaig, or loaded by them**: only permissive licenses, which allow a program under Apache 2.0. CI refuses a license that is not in [`licenses/allowed.txt`](licenses/allowed.txt). When there is a choice, such as `Apache-2.0 OR GPL-2.0-only`, Soaig takes the permissive one.
- **Next to them in the images**: the packages of Alpine and Debian, some under the GPL, the LGPL or the MPL. They are separate programs and libraries, that Soaig does not change and does not link. They keep their own license, and each distribution publishes their sources.
- **Tools**: they build and test Soaig, and nobody receives them with it.

The texts of the licenses are in the images, in `/usr/share/licenses/soaig`, and in `soaigctl-licenses.txt` next to each version of `soaigctl`. The portal serves its own in `/portal/licenses.md`.

## Files and libraries added to the images

The plugins of the marketplace bring their own, with their licenses: see [soaig-marketplace](https://github.com/soaig-org/soaig-marketplace).

| Part | Where | License |
| --- | --- | --- |
| [OpenResty](https://openresty.org), with nginx, LuaJIT, PCRE2 and its Lua libraries | Gateway | BSD-2-Clause, BSD-3-Clause and MIT, in `/usr/local/openresty/COPYRIGHT` and `openresty.txt` |
| [OpenSSL](https://www.openssl.org) 3 | Gateway | Apache-2.0 |
| [lua-resty-http](https://github.com/ledgetech/lua-resty-http) | Gateway | BSD-2-Clause |
| [Natural Earth](https://www.naturalearthdata.com), map of the portal | Control plane | Public domain |
| Standard library of [Go](https://go.dev) | Both | BSD-3-Clause |
| [Distroless](https://github.com/GoogleContainerTools/distroless), certificates and time zones of Debian | Control plane | Apache-2.0, and the ones in `/usr/share/doc` |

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
| apk-tools | GPL-2.0-only |
| busybox | GPL-2.0-only |
| busybox-binsh | GPL-2.0-only |
| ca-certificates-bundle | MPL-2.0 AND MIT |
| jemalloc | BSD-2-Clause |
| libapk | GPL-2.0-only |
| libcrypto3 | Apache-2.0 |
| libgcc | GPL-2.0-or-later AND LGPL-2.1-or-later |
| libssl3 | Apache-2.0 |
| libstdc++ | GPL-2.0-or-later AND LGPL-2.1-or-later |
| musl | MIT |
| musl-utils | MIT AND BSD-2-Clause AND GPL-2.0-or-later |
| scanelf | GPL-2.0-only |
| ssl_client | GPL-2.0-only |
| tzdata | Public-Domain |
| zlib | Zlib |

## Tools that Soaig does not distribute

They build and test it. Their licenses do not reach what they produce.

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
| gitleaks, lefthook, zizmor, luacheck, busted, luacov, CodeQL action, the actions of GitHub | MIT |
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
