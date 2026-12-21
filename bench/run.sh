#!/bin/sh
# Compares the throughput of Soaig and Kong on this machine.
#
#   bench/run.sh [SECONDS] [ROUNDS]
#
# Each gateway, the upstream and the load generator have CPUs of their own.
# Rounds alternate between the gateways, and the median is kept. Set GATEWAY_CPUS,
# UPSTREAM_CPUS and LOAD_CPUS on a larger machine. Fails when Soaig is under
# MINIMUM percent of Kong.
set -eu
cd "$(dirname "$0")/.."

seconds=${1:-15} rounds=${2:-3}
gateway_cpus=${GATEWAY_CPUS:-0} upstream_cpus=${UPSTREAM_CPUS:-1} load_cpus=${LOAD_CPUS:-2,3}
connections=${CONNECTIONS:-64} minimum=${MINIMUM:-90}
soaig_image=${SOAIG_GATEWAY_IMAGE:-soaig-gateway} load_image=${SOAIG_BENCH_IMAGE:-soaig-bench}
kong_image=kong:3.9@sha256:f39e2df1b00f104c8c430f423e6753b669a901da7bb420803524dafdf6594683
nginx_image=openresty/openresty:1.31.9.1-2-alpine@sha256:604c8c67ac5531f564c4ad282a8c3bb137c5a5ecb6caefb6e4354fae9d96b637

count() { nproc_list=$(echo "$1" | tr ',' ' '); total=0
  for part in $nproc_list; do total=$((total + ${part#*-} - ${part%-*} + 1)); done; echo $total; }
workers=$(count "$gateway_cpus")
work=$(mktemp -d)
network=soaig-bench-$$

cleanup() {
  docker rm -f "$network-upstream" "$network-gateway" > /dev/null 2>&1 || true
  docker network rm "$network" > /dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

docker network create "$network" > /dev/null
docker run -d --name "$network-upstream" --network "$network" --network-alias upstream --cpuset-cpus "$upstream_cpus" \
  -v "$PWD/bench/upstream.conf:/upstream.conf:ro" "$nginx_image" openresty -c /upstream.conf -g 'daemon off;' > /dev/null

start_gateway() { # soaig|kong CONFIG
  chmod 644 "$2"
  if [ "$1" = soaig ]; then
    set -- -e SOAIG_CONFIG=/config.yaml -e SOAIG_WORKERS="$workers" -e SOAIG_ACCESS_LOG=off -v "$2:/config.yaml:ro" "$soaig_image"
  else
    set -- -e KONG_DATABASE=off -e KONG_DECLARATIVE_CONFIG=/config.yaml -e KONG_NGINX_WORKER_PROCESSES="$workers" \
      -e KONG_PROXY_ACCESS_LOG=off -e KONG_ADMIN_LISTEN=off -v "$2:/config.yaml:ro" "$kong_image"
  fi
  docker run -d --name "$network-gateway" --network "$network" --network-alias gateway --cpuset-cpus "$gateway_cpus" "$@" > /dev/null
}

load() { # SECONDS ROUTES
  docker run --rm --network "$network" --cpuset-cpus "$load_cpus" -e ROUTES="$2" -v "$PWD/bench/load.lua:/load.lua:ro" "$load_image" \
    wrk -t "$(count "$load_cpus")" -c "$connections" -d "$1s" -s /load.lua -H 'X-API-Key: benchmark-key' http://gateway:8000
}

wait_gateway() {
  attempts=60
  until docker run --rm --network "$network" "$load_image" curl -fs -o /dev/null -H 'X-API-Key: benchmark-key' http://gateway:8000/service-1/; do
    attempts=$((attempts - 1))
    [ "$attempts" -gt 0 ] || { docker logs "$network-gateway" >&2; exit 1; }
    sleep 1
  done
}

measure() { # soaig|kong ROUTES PLUGINS: appends "requests/s p50 p99 errors"
  sh bench/config.sh "$1" "$2" "$3" > "$work/config.yaml"
  start_gateway "$1" "$work/config.yaml"
  wait_gateway
  load 3 "$2" > /dev/null
  load "$seconds" "$2" | awk '/^RESULT/ { print $2, $3, $4, $5 }' > "$work/last"
  echo "$1, $2 route(s), $3: $(cat "$work/last")" >&2
  cat "$work/last" >> "$work/$1-$2-$3"
  docker rm -f "$network-gateway" > /dev/null
}

median() { sort -n -k1 "$1" | awk '{ line[NR] = $0 } END { print line[int((NR + 1) / 2)] }'; }

echo "$workers worker(s), $connections connections, median of $rounds rounds of $seconds s"
echo
echo "| Scenario | Soaig req/s | Kong req/s | Ratio | Soaig p50 / p99 | Kong p50 / p99 | Errors |"
echo "| --- | --- | --- | --- | --- | --- | --- |"
failed=0
for scenario in "1 none" "100 none" "100 limit" "100 limit+key"; do
  routes=${scenario% *} plugins=${scenario#* }
  for _ in $(seq "$rounds"); do
    measure soaig "$routes" "$plugins"
    measure kong "$routes" "$plugins"
  done
  line="$(median "$work/soaig-$routes-$plugins") $(median "$work/kong-$routes-$plugins")"
  echo "$line" | awk -v routes="$routes" -v plugins="$plugins" -v minimum="$minimum" '{
    ratio = $1 / $5 * 100
    printf "| %d route(s), plugins: %s | %d | %d | %.0f%% | %.1f / %.1f ms | %.1f / %.1f ms | %d / %d |\n", routes, plugins, $1, $5, ratio, $2, $3, $6, $7, $4, $8
    exit ratio < minimum
  }' || failed=1
done
[ "$failed" = 0 ] || { echo; echo "Soaig is under $minimum% of Kong."; exit 1; }
