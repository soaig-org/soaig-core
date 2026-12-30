# 0077. Compress the answers in a plugin, with the libraries of the encodings

## Context

The gateway gave every answer as large as the service made it. People want to choose the encoding, by service or by route: gzip, Brotli or Zstandard.

nginx has a module for gzip only. Its directives are fixed for a location, and all the routes of Soaig share the same ones. The modules for Brotli and Zstandard are not part of nginx: they must be compiled for each of its versions, and have the same limit.

## Decision

- A plugin, `compression`, calls the libraries zlib, Brotli and Zstandard itself, through the FFI of LuaJIT. One code serves the three, each route has its own settings, and nginx stays the one of OpenResty.
- The image has two more packages of Alpine, `brotli-libs` and `zstd-libs`: 1.6 MB, about 0.8 MB to download. zlib was already there. A library is only loaded when a configuration names its encoding.
- The plugin runs after all the others, so that they read and keep the answers as the service wrote them.
- Three levels with names, not the numbers of each library, which do not compare. The highest numbers are left out: they block a worker for several milliseconds. The libraries look 256 KB back at most, to limit the memory of each answer.
- The answers to the requests with a cookie or with `Authorization: Basic` are not compressed by default, against the attack BREACH. Only a browser that adds the rights of its user by itself can be used for it, so the APIs with keys and tokens are not concerned.
- The SDK gives the header that the client sent, `soaig.request.client_header`, for `Accept-Encoding`, `Authorization` and `Cookie`: several plugins remove them before the service sees them.

## Consequences

- A route without the plugin pays nothing. One that uses it pays processor time for each answer, those of `response-cache` included.
- An image of the gateway without these libraries refuses a configuration that needs them.
- The bodies of the requests are not compressed nor decompressed.
