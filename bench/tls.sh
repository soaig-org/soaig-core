#!/bin/sh
# Measures what TLS costs to Soaig on this machine.
#
#   bench/tls.sh [SECONDS] [ROUNDS]
#
# Clients call with TLS and without it, on connections that stay open and on a new
# connection for each request, which costs a handshake. The rounds alternate and the
# median is kept. The certificate is ECDSA P-256. A handshake costs more to the load
# generator than to the gateway: give it twice the CPUs of the gateway at least.
set -eu
cd "$(dirname "$0")/.."
. bench/common.sh

seconds=${1:-15} rounds=${2:-3} routes=100
gateway_cpus=${GATEWAY_CPUS:-0} upstream_cpus=${UPSTREAM_CPUS:-1} load_cpus=${LOAD_CPUS:-2,3}
connections=${CONNECTIONS:-64}
soaig_image=${SOAIG_GATEWAY_IMAGE:-soaig-gateway} load_image=${SOAIG_BENCH_IMAGE:-soaig-bench}
workers=$(count "$gateway_cpus")
work=$(mktemp -d)
network=soaig-bench-tls-$$

cleanup() {
  docker rm -fv "$network-upstream" "$network-gateway" > /dev/null 2>&1 || true
  docker network rm "$network" > /dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

docker run --rm "$load_image" sh -c 'openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
  -subj /CN=gateway -days 2 -keyout /tmp/key -out /tmp/certificate 2> /dev/null && cat /tmp/key /tmp/certificate' > "$work/tls.pem"
chmod 755 "$work"
chmod 644 "$work/tls.pem"

docker network create "$network" > /dev/null
docker run -d --name "$network-upstream" --network "$network" --network-alias upstream --cpuset-cpus "$upstream_cpus" \
  -v "$PWD/bench/upstream.conf:/upstream.conf:ro" "$nginx_image" openresty -c /upstream.conf -g 'daemon off;' > /dev/null

client() { # COMMAND: a new connection for each request needs more ports than the default
  docker run --rm --network "$network" --cpuset-cpus "$load_cpus" -e ROUTES="$routes" -v "$PWD/bench/load.lua:/load.lua:ro" \
    --sysctl net.ipv4.ip_local_port_range="1024 65535" --sysctl net.ipv4.tcp_tw_reuse=1 "$load_image" "$@"
}

load() { # SECONDS TLS
  case $2 in
    off | off-new-connection) url=http://gateway:8000 ;;
    *) url=https://gateway:8443 ;;
  esac
  case $2 in
    *new-connection) connection=close ;;
    *) connection=keep-alive ;;
  esac
  client wrk -t "$(count "$load_cpus")" -c "$connections" -d "$1s" -s /load.lua \
    -H 'X-API-Key: benchmark-key' -H "Connection: $connection" "$url"
}

measure() { # PLUGINS TLS: appends "requests/s p50 p99 errors memory"
  sh bench/config.sh soaig "$routes" "$1" > "$work/config.yaml"
  chmod 644 "$work/config.yaml"
  docker run -d --name "$network-gateway" --network "$network" --network-alias gateway --cpuset-cpus "$gateway_cpus" \
    -e SOAIG_CONFIG=/config.yaml -e SOAIG_WORKERS="$workers" -e SOAIG_ACCESS_LOG=off \
    -e SOAIG_TLS_CERTIFICATE=/tls.pem -e SOAIG_TLS_KEY=/tls.pem \
    -v "$work/config.yaml:/config.yaml:ro" -v "$work/tls.pem:/tls.pem:ro" "$soaig_image" > /dev/null
  client curl -fsk --retry 60 --retry-delay 1 --retry-all-errors -o /dev/null -H 'X-API-Key: benchmark-key' https://gateway:8443/service-1/ ||
    { docker logs "$network-gateway" >&2; exit 1; }
  load 3 "$2" > /dev/null
  before=$(cpu_time)
  load "$seconds" "$2" | awk '/^RESULT/ { print $2, $3, $4, $5 }' > "$work/result"
  used=$(($(cpu_time) - before))
  echo "$(cat "$work/result") $(memory "$network-gateway")" > "$work/last"
  echo "$1, $2: $(cat "$work/last"), $(awk -v used="$used" -v seconds="$seconds" 'BEGIN { printf "%.1f", used / seconds / 1e6 }') CPU(s) used" >&2
  cat "$work/last" >> "$work/$1-$2"
  docker rm -fv "$network-gateway" > /dev/null
}

# Microseconds of CPU of the gateway. Below its CPUs, the load generator is the limit.
cpu_time() { docker exec "$network-gateway" sed -n 's/^usage_usec //p' /sys/fs/cgroup/cpu.stat; }

echo "$workers worker(s), $connections connections, $routes routes, median of $rounds rounds of $seconds s"
echo
echo "| Plugins | TLS | Requests/s | p50 / p99 | Errors |"
echo "| --- | --- | --- | --- | --- |"
for plugins in none limit+key; do
  for _ in $(seq "$rounds"); do
    for tls in off keep-alive off-new-connection new-connection; do measure "$plugins" "$tls"; done
  done
  for tls in off keep-alive off-new-connection new-connection; do
    result=$(median "$work/$plugins-$tls")
    print_measure "$workers" "$connections" "$routes" "$(plugin_names "$plugins")" GET "$tls" "$result" >> "$work/measures"
    echo "$result" | awk -v plugins="$plugins" -v tls="$tls" '{ printf "| %s | %s | %d | %.1f / %.1f ms | %d |\n", plugins, tls, $1, $2, $3, $4 }'
  done
done
echo
cat "$work/measures"
