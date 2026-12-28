# Benchmark

`run.sh` compares the throughput of Soaig and Kong on the same machine, with the same configuration and one after the other.

```bash
docker build -f docker/gateway.Dockerfile -t soaig-gateway .
docker build -f docker/bench.Dockerfile -t soaig-bench .
bench/run.sh 30 5   # 5 rounds of 30 seconds
```

The scenarios are the ones of Kong: one route without plugin, 100 routes without plugin, 100 routes with rate limiting, 100 routes with rate limiting and key authentication. Rate limiting counts on the node in both cases. Access logs are off.

The gateway, the upstream and the load generator run on separate CPUs, one each by default. Read the ratio, not the absolute numbers: they depend on the machine, and results from a laptop or a virtual machine vary by several percent.

What it does not measure: large bodies, slow upstreams, and hours of traffic.

## Other gateways

`compare.sh` runs three of these scenarios, with 100 routes, on Soaig, Kong, Apache APISIX, Traefik, Tyk and Higress, all in their open source version:

```bash
bench/compare.sh 10 3
GATEWAYS="soaig traefik" bench/compare.sh 10 3
```

Each gateway keeps its default settings, except for what makes the work the same: one worker for each CPU, no access log, no database, quotas counted on the node. Tyk needs a Redis for its keys. Higress runs from its all-in-one image without its console, and its part that prepares the configuration shares the CPUs of the gateway. Traefik has no API keys in its open source version, so it has no result in the last scenario. The last column is the number of CPUs that the gateway used: under the ones it was given, the load generator or the upstream was the limit.

We are not experts of the other gateways. If a setting is unfair to one of them, open an issue.

## Cost of TLS

`tls.sh` calls Soaig with and without TLS, on connections that stay open and on a new connection for each request:

```bash
UPSTREAM_CPUS=1,2 LOAD_CPUS=3-8 bench/tls.sh 20 3
```

A handshake costs much more than the encryption of a request, and more to the client than to the gateway. Each round prints the CPUs that the gateway used: when it did not use all of its own, the load generator was the limit, and the result says nothing of Soaig.

## Cost of the firewall

`waf.sh` sends the same requests to a route without the plugin `waf` and to a route with it, in the mode that blocks:

```bash
bench/waf.sh 15 3
```

With one connection, the difference between the two latencies is the time of an inspection. With 64, the throughput shows how many requests a CPU inspects. The engine shares the CPUs of the gateway, chosen with `GATEWAY_CPUS`.

## Results for the calculator

Each script ends with lines that start with `MEASURE`. They feed the calculator of [soaig-docs](https://github.com/soaig-org/soaig-docs), with its command `tools/abaques.py`.
