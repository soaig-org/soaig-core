# Benchmark

`run.sh` compares the throughput of Soaig and Kong on the same machine, with the same configuration and one after the other.

```bash
docker build -f docker/gateway.Dockerfile -t soaig-gateway .
docker build -f docker/bench.Dockerfile -t soaig-bench .
bench/run.sh 30 5   # 5 rounds of 30 seconds
```

The scenarios are the ones of Kong: one route without plugin, 100 routes without plugin, 100 routes with rate limiting, 100 routes with rate limiting and key authentication. Rate limiting counts on the node in both cases. Access logs are off.

The gateway, the upstream and the load generator run on separate CPUs, one each by default. Read the ratio, not the absolute numbers: they depend on the machine, and results from a laptop or a virtual machine vary by several percent.

What it does not measure: HTTPS, large bodies, slow upstreams, and hours of traffic.

## Cost of the firewall

`waf.sh` sends the same requests to a route without the plugin `waf` and to a route with it, in the mode that blocks:

```bash
bench/waf.sh 15 3
```

With one connection, the difference between the two latencies is the time of an inspection. With 64, the throughput shows how many requests a CPU inspects. The engine shares the CPUs of the gateway, chosen with `GATEWAY_CPUS`.
