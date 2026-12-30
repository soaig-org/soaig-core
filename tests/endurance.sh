# shellcheck shell=sh
# Loads the running stack without a break while its configuration keeps changing,
# and checks that no request fails and that memory stays flat. Sourced by
# "./start.sh test endurance [seconds]", which defines compose and soaigctl.

seconds=${ENDURANCE_SECONDS:-120}
routes=20
key=endurance-key
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Most plugins at once. The number changes a header and one more route.
endurance_config() {
  cat <<EOF
format: soaig/v1
workspace: endurance
consumers: [{name: load}]
keys: [{name: load, consumer: load, sha256: $(printf %s "$key" | sha256sum | cut -d' ' -f1)}]
upstreams:
  - name: echo
    targets: [{host: echo, port: 8080}, {host: echo, port: 8080, weight: 2}]
    health_check: {interval: 1}
services: [{name: echo, host: echo, upstream: echo}]
plugins:
  - {name: id, plugin: correlation-id}
  - {name: metrics, plugin: prometheus}
  - {name: key, plugin: key-auth}
  - {name: quota, plugin: rate-limiting, config: {shared: true, limits: [{window: second, limit: 1000000}, {window: day, limit: 1000000000}]}}
  - {name: request, plugin: request-transformer, config: {headers: {set: {X-Round: "$1"}}}}
  - {name: response, plugin: response-transformer, config: {headers: {set: {X-Round: "$1"}}}}
  - {name: logs, plugin: http-log, config: {url: "http://echo:8080/status/200"}}
  - {name: exchanges, plugin: fluent-bit, config: {url: "http://echo:8080/status/200"}}
  - {name: traces, plugin: opentelemetry, config: {endpoint: "http://echo:8080/status/200", sampling_ratio: 0.1}}
routes:
  - {name: round-$1, service: echo, paths: [/round-$1]}
EOF
  for i in $(seq "$routes"); do echo "  - {name: r$i, service: echo, paths: [/service-$i]}"; done
}

# Private memory of the workers, in kB. Shared memory has a fixed size.
memory() {
  # The container expands the command.
  # shellcheck disable=SC2016
  compose exec -T gateway sh -c 'cat $(pgrep -f "[n]ginx: worker" | sed "s|.*|/proc/&/status|")' | awk '/^RssAnon/ { total += $2 } END { print total }'
}

# Fails when the workspace is left from a previous run, which is fine.
compose exec -T gateway wget -qO /dev/null --header "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  --post-data '{"name":"endurance"}' http://control-plane:8001/v1/workspaces 2> /dev/null || true
endurance_config 0 | soaigctl apply - > /dev/null
ready gateway
sleep 2
docker image inspect soaig-load > /dev/null 2>&1 || docker build --quiet -f docker/load.Dockerfile -t soaig-load . > /dev/null
network=$(docker inspect --format '{{range $name, $_ := .NetworkSettings.Networks}}{{$name}}{{end}}' "$(compose ps -q gateway)")

docker run --rm --network "$network" -e ROUTES="$routes" -v "$PWD/tests/load.lua:/load.lua:ro" soaig-load \
  wrk -t 1 -c 32 -d "${seconds}s" -s /load.lua -H "X-API-Key: $key" http://gateway:8000 > "$work/load" &
load=$!

start_time=$(date +%s)
round=0
while elapsed=$(($(date +%s) - start_time)) && [ "$elapsed" -lt $((seconds - 3)) ]; do
  round=$((round + 1))
  endurance_config "$round" | soaigctl apply - > /dev/null
  echo "$elapsed $(memory)" >> "$work/memory"
  sleep 3
done
wait "$load" || true

echo "$round configurations in $seconds s"
awk '/^RESULT/ {
  printf "%d requests/s, p50 %.1f ms, p99 %.1f ms, %d errors\n", $2, $3, $4, $5
  found = 1; failed = $5 > 0
} END { exit !found || failed }' "$work/load" || { echo "FAILED: some requests were lost" >&2; cat "$work/load" >&2; exit 1; }

# Peaks are compared, because garbage collection makes memory go up and down.
awk -v seconds="$seconds" '
  $1 >= seconds * 0.2 && $1 < seconds * 0.4 && $2 > before { before = $2 }
  $1 >= seconds * 0.8 && $2 > after { after = $2 }
  END {
    printf "memory of the workers: %.0f MB, then %.0f MB\n", before / 1024, after / 1024
    exit !(before > 0 && after > 0 && after <= before * 1.2 + 5120)
  }' "$work/memory" || { echo "FAILED: memory keeps growing" >&2; cat "$work/memory" >&2; exit 1; }

printf 'format: soaig/v1\nworkspace: endurance\nupstreams:\nservices:\nroutes:\nconsumers:\nkeys:\nplugins:\n' | soaigctl apply - > /dev/null
