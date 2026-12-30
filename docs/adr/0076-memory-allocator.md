# 0076. Give jemalloc to nginx

## Context

Version 0.11.0 lost 3.6% of its requests when each one opens a connection of TLS, on one CPU ([issue 272](https://github.com/soaig-org/soaig-core/issues/272)). The loss came with mutual TLS, even for who does not use it, but its code was not slower.

nginx and OpenSSL ask for buffers of 1 to 32 KB at each connection. The allocator of musl, the C library of Alpine, often makes a mapping for one or a few of them, and gives it back to the kernel as soon as they are free. How often depends on what else is in memory: any change of the code moves it, and so does a restart. The same code made 2 page faults for each request after one start, and 6 after another.

## Decision

- The image holds the package jemalloc of Alpine. The entrypoint gives it to nginx with `LD_PRELOAD`.
- The agent and the engines of the plugins keep their own allocators.
- An image without the library works: musl then ignores the variable. A test checks that the published image does use it.

Other ways that were tried or considered:

- **Keep some blocks of each size** when a worker starts, without a dependency: still 2 to 5 page faults for each request.
- **mimalloc**: as fast, with more memory, and Alpine builds it with guards that we did not measure.
- **An image based on glibc**: larger, and a change for everyone who extends the image.

## Consequences

- On the reference machine (Apple M5 Pro, arm64), against 0.11.0:

| | 1 CPU | 4 CPUs |
| --- | --- | --- |
| New connection of TLS for each request | +9.5% | +5.9% |
| TLS, connections that stay open | +3.5% | +3.3% |
| HTTP, connections that stay open | +16.5% | +4.7% |
| Peak of memory at rest | 38 to 48 MB | 70 to 85 MB |
| Peak of memory, new connections of TLS | 56 to 66 MB | 110 to 153 MB |

- Almost no page fault is left: 0.03 or less for each request, against 0.1 to 5.
- One arena, a smaller cache or a faster return of the memory to the kernel did not reduce the memory, except returning it at once, which brings the page faults back. The settings stay the default ones.
- The image has two more packages, jemalloc and libstdc++ that it needs: 87.8 to 93.9 MB.
- Two measures of the throughput of TLS can be compared again: the start does not decide any more.
