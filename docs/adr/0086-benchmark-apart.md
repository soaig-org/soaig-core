# 0086. Keep the benchmark in a repository of its own

## Context

This repository holds the scripts that measure the throughput of Soaig, the cost of TLS and the one of the plugin `waf`, and that compare Soaig with other gateways. They only use the published image of the gateway. Nobody needs them to run Soaig or to change it, and the CI never ran them.

The other tests are different: they say whether a change is good, so they must change with the code, in the same pull request.

## Decision

- What says whether a change of the core is good stays here: the unit, integration, resilience, endurance and chaos tests.
- What measures Soaig from the outside, or compares it with another product, is in the repository [soaig-bench](https://github.com/soaig-org/soaig-bench). This completes [0081](0081-minimal-core.md).
- The endurance test keeps a small load generator of its own, in `docker/load.Dockerfile`, rather than depend on another repository.
- `bench/README.md` stays, because public pages lead to it.

## Consequences

- Anyone can repeat a measure without the code of Soaig: the scripts take the published image.
- To measure a change that is not published, build the image here, then give its name to the scripts of soaig-bench.
- The scripts are tested there with a published version. A change here that breaks them is seen when they follow the next version.
- Two load generators read the clock the same way. A correction of one is also for the other.
