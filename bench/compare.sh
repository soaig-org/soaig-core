#!/bin/sh
# Compares Soaig with other open source gateways on this machine.
#
#   bench/compare.sh [SECONDS] [ROUNDS]
#
# The gateway, the upstream and the load generator have CPUs of their own. Each round
# measures every gateway, one after the other, and the median is kept. GATEWAYS limits
# the list. Set GATEWAY_CPUS, UPSTREAM_CPUS and LOAD_CPUS on a larger machine.
set -eu
cd "$(dirname "$0")/.."
. bench/common.sh

seconds=${1:-10} rounds=${2:-3}
gateways=${GATEWAYS:-soaig kong apisix traefik tyk higress}
gateway_cpus=${GATEWAY_CPUS:-0} upstream_cpus=${UPSTREAM_CPUS:-1} load_cpus=${LOAD_CPUS:-2,3}
connections=${CONNECTIONS:-64} routes=100
soaig_image=${SOAIG_GATEWAY_IMAGE:-soaig-gateway} load_image=${SOAIG_BENCH_IMAGE:-soaig-bench}
kong_image=kong:3.9@sha256:f39e2df1b00f104c8c430f423e6753b669a901da7bb420803524dafdf6594683
apisix_image=apache/apisix:3.21.0-debian@sha256:1741a8e1186e5c39ea10e6b4fb3e682534d1705efb8328195de5b41ad0657380
traefik_image=traefik:v3.8.3@sha256:1b619d8d1a5b81c0669c88bb131d09e8fbf578f5105e6d4bc516121ef7db0a09
tyk_image=tykio/tyk-gateway:v5.17.0@sha256:b95930e3ec5150b6f849c90c827d3d8313308e36a26fcb01b96ef13907deb8d6
higress_image=higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/all-in-one:2.2.8@sha256:dee41e6f63958b6754565a80aa0e98ef2544bf14eff0491249a936315229bd4f
redis_image=valkey/valkey:8-alpine@sha256:bed06242130285d540e3ab29a3a4128b72a05aeef0753d89320d5c1bd9a3998f

workers=$(count "$gateway_cpus")
work=$(mktemp -d)
network=soaig-compare-$$

cleanup() {
  docker rm -fv "$network-upstream" "$network-gateway" "$network-redis" > /dev/null 2>&1 || true
  docker network rm "$network" > /dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# Traefik keeps the API keys for its paid version.
supported() { [ "$1/$2" != traefik/limit+key ]; }

in_network() { docker run --rm --network "$network" "$load_image" "$@"; }

run_gateway() { # OPTIONS IMAGE [ARGUMENTS]
  docker run -d --name "$network-gateway" --network "$network" --network-alias gateway --cpuset-cpus "$gateway_cpus" "$@" > /dev/null
}

start_gateway() { # GATEWAY PLUGINS
  config=$work/config
  rm -rf "$config" && mkdir "$config"
  case $1 in
    tyk | higress) sh "bench/$1.sh" "$config" "$routes" "$2" ;;
    *) sh bench/config.sh "$1" "$routes" "$2" > "$config/config.yaml" ;;
  esac
  chmod -R a+rX "$work"
  case $1 in
    soaig)
      run_gateway -e SOAIG_CONFIG=/config.yaml -e SOAIG_WORKERS="$workers" -e SOAIG_ACCESS_LOG=off \
        -v "$config/config.yaml:/config.yaml:ro" "$soaig_image"
      ;;
    kong)
      run_gateway -e KONG_DATABASE=off -e KONG_DECLARATIVE_CONFIG=/config.yaml -e KONG_NGINX_WORKER_PROCESSES="$workers" \
        -e KONG_PROXY_ACCESS_LOG=off -e KONG_ADMIN_LISTEN=off -v "$config/config.yaml:/config.yaml:ro" "$kong_image"
      ;;
    apisix)
      cat > "$config/apisix.yaml" << EOF
apisix: {node_listen: 8000, enable_ipv6: false}
deployment: {role: data_plane, role_data_plane: {config_provider: yaml}}
nginx_config: {worker_processes: $workers, http: {enable_access_log: false}}
EOF
      chmod a+r "$config/apisix.yaml"
      run_gateway -e APISIX_STAND_ALONE=true -v "$config/apisix.yaml:/usr/local/apisix/conf/config.yaml" \
        -v "$config/config.yaml:/usr/local/apisix/conf/apisix.yaml:ro" "$apisix_image"
      ;;
    traefik)
      run_gateway -v "$config/config.yaml:/config.yaml:ro" "$traefik_image" --entryPoints.web.address=:8000 \
        --providers.file.filename=/config.yaml --global.checkNewVersion=false --global.sendAnonymousUsage=false
      ;;
    tyk)
      run_gateway -v "$config/apps:/opt/tyk-gateway/apps:ro" -v "$config/tyk.conf:/opt/tyk-gateway/tyk.conf:ro" "$tyk_image"
      ;;
    higress)
      # Its files are copied, since it writes next to them. Its access log has no option.
      run_gateway -e MODE=gateway -e O11Y=off -e GATEWAY_HTTP_PORT=8000 -e GATEWAY_AUTO_HTTPS_ENABLED=false \
        -e GATEWAY_CONCURRENCY="$workers" -v "$config:/bench:ro" --entrypoint sh "$higress_image" -c '
          mkdir -p /data && cp -r /bench/* /data/
          sed -i "s|accessLogFile: /dev/stdout|accessLogFile: \"\"|" /opt/data/defaultConfig/configmaps/higress-config.yaml
          exec supervisord -c /etc/supervisor/conf.d/supervisord.conf'
      ;;
  esac
}

ready() { in_network curl -fs -o /dev/null -H 'X-API-Key: benchmark-key' "http://gateway:8000/service-$routes/"; }

wait_gateway() { # GATEWAY PLUGINS
  attempts=60
  until { [ "$1/$2" != tyk/limit+key ] || in_network curl -fs -o /dev/null -H 'X-Tyk-Authorization: benchmark-admin' \
    -d "$(cat "$work/config/key.json")" http://gateway:8000/tyk/keys/benchmark-key; } && ready; do
    attempts=$((attempts - 1))
    [ "$attempts" -gt 0 ] || { docker logs "$network-gateway" >&2; exit 1; }
    sleep 1
  done
}

# A gateway that lets a request without a key pass does not do the work of the others.
check_key() {
  status=$(in_network curl -s -o /dev/null -w '%{http_code}' http://gateway:8000/service-1/)
  [ "$status" = 401 ] || { echo "$1 answers $status without a key." >&2; exit 1; }
}

load() { # SECONDS
  docker run --rm --network "$network" --cpuset-cpus "$load_cpus" -e ROUTES="$routes" -v "$PWD/bench/load.lua:/load.lua:ro" "$load_image" \
    wrk -t "$(count "$load_cpus")" -c "$connections" -d "$1s" -s /load.lua -H 'X-API-Key: benchmark-key' http://gateway:8000
}

# CPU time of the gateway since its start, in microseconds. Read next to the container,
# since the images of Tyk and Traefik do not all have a shell.
cpu_time() {
  docker run --rm --cgroupns host -v /sys/fs/cgroup:/cgroup:ro "$load_image" \
    sh -c 'cat "$(find /cgroup -type d -name "*$1*" | head -1)/cpu.stat"' sh "$(docker inspect -f '{{.Id}}' "$network-gateway")" |
    awk '$1 == "usage_usec" { print $2 }'
}

measure() { # GATEWAY PLUGINS: appends "requests/s p50 p99 errors cpus"
  start_gateway "$1" "$2"
  wait_gateway "$1" "$2"
  [ "$2" != limit+key ] || check_key "$1"
  load 3 > /dev/null
  before=$(cpu_time)
  load "$seconds" | awk '/^RESULT/ { print $2, $3, $4, $5 }' > "$work/result"
  cpus=$(echo "$before $(cpu_time) $seconds" | awk '{ printf "%.2f", ($2 - $1) / $3 / 1e6 }')
  echo "$1, $2: $(cat "$work/result") $cpus" >&2
  echo "$(cat "$work/result") $cpus" >> "$work/$1-$2"
  docker rm -fv "$network-gateway" > /dev/null
}

docker network create "$network" > /dev/null
docker run -d --name "$network-upstream" --network "$network" --network-alias upstream --network-alias upstream.bench \
  --cpuset-cpus "$upstream_cpus" -v "$PWD/bench/upstream.conf:/upstream.conf:ro" "$nginx_image" openresty -c /upstream.conf -g 'daemon off;' > /dev/null
# Tyk keeps its keys there.
docker run -d --name "$network-redis" --network "$network" --network-alias redis --cpuset-cpus "$upstream_cpus" "$redis_image" > /dev/null

echo "$workers worker(s), $connections connections, $routes routes, median of $rounds rounds of $seconds s"
echo
echo "| Plugins | Gateway | Requests/s | p50 | p99 | Errors | CPUs used |"
echo "| --- | --- | --- | --- | --- | --- | --- |"
for plugins in none limit limit+key; do
  for _ in $(seq "$rounds"); do
    for gateway in $gateways; do
      supported "$gateway" "$plugins" || continue
      measure "$gateway" "$plugins"
    done
  done
  for gateway in $gateways; do
    supported "$gateway" "$plugins" || continue
    median "$work/$gateway-$plugins" | awk -v plugins="$plugins" -v gateway="$gateway" \
      '{ printf "| %s | %s | %d | %.1f ms | %.1f ms | %d | %s |\n", plugins, gateway, $1, $2, $3, $4, $5 }'
  done
done
