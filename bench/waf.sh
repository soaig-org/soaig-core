#!/bin/sh
# Measures what the plugin waf adds to a request on this machine.
#
#   bench/waf.sh [SECONDS] [ROUNDS]
#
# The gateway, the upstream and the load generator have CPUs of their own. The rounds
# alternate with and without the plugin, and the median is kept. One connection gives
# the latency, CONNECTIONS of them the throughput. WAF_ENGINE=rust measures the prototype.
set -eu
cd "$(dirname "$0")/.."

seconds=${1:-15} rounds=${2:-3}
gateway_cpus=${GATEWAY_CPUS:-0} upstream_cpus=${UPSTREAM_CPUS:-1} load_cpus=${LOAD_CPUS:-2}
connections=${CONNECTIONS:-64} workers=${WORKERS:-1}
soaig_image=${SOAIG_GATEWAY_IMAGE:-soaig-gateway} load_image=${SOAIG_BENCH_IMAGE:-soaig-bench}
nginx_image=openresty/openresty:1.31.9.1-2-alpine@sha256:604c8c67ac5531f564c4ad282a8c3bb137c5a5ecb6caefb6e4354fae9d96b637
work=$(mktemp -d)
network=soaig-bench-waf-$$

cleanup() {
  docker rm -f "$network-upstream" "$network-gateway" > /dev/null 2>&1 || true
  docker network rm "$network" > /dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

cat > "$work/config.yaml" <<EOF
format: soaig/v1
services: [{name: api, host: upstream, port: 8080}]
routes:
  - {name: without, service: api, paths: [/without]}
  - {name: with, service: api, paths: [/with]}
plugins: [{name: waf, plugin: waf, route: with, config: {mode: block}}]
EOF
chmod 755 "$work"
chmod 644 "$work/config.yaml"

docker network create "$network" > /dev/null
docker run -d --name "$network-upstream" --network "$network" --network-alias upstream --cpuset-cpus "$upstream_cpus" \
  -v "$PWD/bench/upstream.conf:/upstream.conf:ro" "$nginx_image" openresty -c /upstream.conf -g 'daemon off;' > /dev/null
docker run -d --name "$network-gateway" --network "$network" --network-alias gateway --cpuset-cpus "$gateway_cpus" \
  -e SOAIG_CONFIG=/config.yaml -e SOAIG_WORKERS="$workers" -e SOAIG_ACCESS_LOG=off -e SOAIG_WAF_ENGINE="${WAF_ENGINE:-go}" \
  -v "$work/config.yaml:/config.yaml:ro" "$soaig_image" > /dev/null

load() { # SECONDS CONNECTIONS ROUTE OBJECTS
  docker run --rm --network "$network" --cpuset-cpus "$load_cpus" -e ROUTE="$3" -e OBJECTS="$4" \
    -v "$PWD/bench/waf.lua:/load.lua:ro" "$load_image" wrk -t 1 -c "$2" -d "$1s" -s /load.lua http://gateway:8000
}

attempts=60
until docker run --rm --network "$network" "$load_image" curl -fs -o /dev/null http://gateway:8000/with/; do
  attempts=$((attempts - 1))
  [ "$attempts" -gt 0 ] || { docker logs "$network-gateway" >&2; exit 1; }
  sleep 1
done

measure() { # CONNECTIONS ROUTE OBJECTS: appends "requests/s p50 p99 errors"
  load 2 "$1" "$2" "$3" > /dev/null
  load "$seconds" "$1" "$2" "$3" | awk '/^RESULT/ { print $2, $3, $4, $5 }' > "$work/last"
  echo "$1 connection(s), $3 object(s), $2: $(cat "$work/last")" >&2
  cat "$work/last" >> "$work/$1-$2-$3"
}

median() { sort -n -k1 "$1" | awk '{ line[NR] = $0 } END { print line[int((NR + 1) / 2)] }'; }

echo "$workers worker(s) on CPU $gateway_cpus, median of $rounds rounds of $seconds s"
echo
echo "| Request | Connections | Without WAF, req/s | With, req/s | Without, p50 / p99 | With, p50 / p99 | Errors |"
echo "| --- | --- | --- | --- | --- | --- | --- |"
for objects in 0 1 10; do
  for count in 1 "$connections"; do
    for _ in $(seq "$rounds"); do
      measure "$count" without "$objects"
      measure "$count" with "$objects"
    done
    echo "$(median "$work/$count-without-$objects") $(median "$work/$count-with-$objects")" |
      awk -v objects="$objects" -v count="$count" '{
        request = objects == 0 ? "GET" : "POST, " objects " JSON object(s)"
        printf "| %s | %d | %d | %d | %.2f / %.2f ms | %.2f / %.2f ms | %d / %d |\n", request, count, $1, $5, $2, $3, $6, $7, $4, $8
      }'
  done
done
