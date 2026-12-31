# 0079. Compress the answers in a plugin of the marketplace, which brings its libraries

## Context

The gateway gave every answer as large as the service made it. People want to choose the encoding, by service or by route: gzip, Brotli or Zstandard.

nginx has a module for gzip only. Its directives are fixed for a location, and all the routes of Soaig share the same ones. The modules for Brotli and Zstandard are not part of nginx: they must be compiled for each of its versions, and have the same limit.

The libraries of Brotli and Zstandard take 1.6 MB, about 0.8 MB to download. The image of the gateway must stay as small as possible, for the many gateways that compress nothing.

## Decision

- A plugin, `compression`, calls the libraries of gzip, Brotli and Zstandard itself, through the FFI of LuaJIT. One code serves the three, each route has its own settings, and nginx stays the one of OpenResty.
- The plugin is not in the image: an administrator installs it from the marketplace. Its package, one for each architecture, holds the libraries of Brotli and Zstandard that Alpine compiled, and [zlib-rs](https://github.com/trifectatechfoundation/zlib-rs) for gzip, with their licenses. nginx keeps the zlib of the image, which takes about twice the processor time for an answer of 32 KB. A library is only loaded when a configuration names its encoding.
- Its code lives in `marketplace/plugins/`, apart from the plugins of the image. The control plane does not know it before it is installed, as for any other plugin of the marketplace.
- The plugin runs after all the others, so that they read and keep the answers as the service wrote them.
- Three levels with names, not the numbers of each library, which do not compare. The highest numbers are left out: they block a worker for several milliseconds. The libraries look 256 KB back at most, to limit the memory of each answer.
- The answers to the requests with a cookie or with `Authorization: Basic` are not compressed by default, against the attack BREACH. Only a browser that adds the rights of its user by itself can be used for it, so the APIs with keys and tokens are not concerned.
- The SDK gives the header that the client sent, `soaig.request.client_header`, for `Accept-Encoding`, `Authorization` and `Cookie`: several plugins remove them before the service sees them.

## Consequences

- A route without the plugin pays nothing. One that uses it pays processor time for each answer, those of `response-cache` included.
- The image does not grow. A gateway without a control plane needs the package in `/etc/soaig/plugins`.
- A gateway whose volume `/var/lib/soaig` is mounted with `noexec` cannot load the libraries of a package: it refuses a configuration that needs them.
- A security fix of these libraries needs a new version of the plugin, not a new image.
- The bodies of the requests are not compressed nor decompressed.
