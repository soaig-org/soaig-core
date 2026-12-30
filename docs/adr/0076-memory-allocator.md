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

- Less than 0.4 page fault for each new connection of TLS, whatever the start. On a virtual machine of 4 CPUs, where results vary, the gateway served 10 to 20% more requests with a new connection each, and 3 to 5% more on connections that stay open.
- A gateway with one worker uses 6 to 8 MB more.
- The image has two more packages: jemalloc, and libstdc++ that it needs.
- Two measures of the throughput of TLS can be compared again: the start does not decide any more.
