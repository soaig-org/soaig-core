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
