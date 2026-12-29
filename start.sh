#!/bin/sh
# Starts Soaig in containers for development. Docker is the only requirement.
set -eu
cd "$(dirname "$0")"

usage() {
  cat <<'EOF'
Usage: ./start.sh [command]

  (none)               start the gateway, the control plane, PostgreSQL, Valkey and a test API
  --obs                also start Prometheus and Grafana
  --standalone         start the gateway alone, on examples/orders.yaml
  --demo               start the read-only demonstration of deploy/demo
  logs [container]     follow the logs
  test [part]          run every test, or a part: lua, go, waf, mapper, stack, images
                       or demo
  test endurance [s]   load the stack for that many seconds, 120 by default
  test chaos [n] [s]   break everything around two gateways, n times each way, in the
                       order given by the seed s, 1 time and at random by default
  stop                 stop everything and keep the data
  reset                stop everything and delete the data
EOF
}

say() { printf '%s\n' "$*"; }
die() { say "$*" >&2; exit 1; }

# deploy/dev/compose.override.yml holds your local changes, if any.
compose() {
  if [ -n "${override:-}" ]; then
    set -- -f "$override" "$@"
  elif [ -f deploy/dev/compose.override.yml ]; then
    set -- -f deploy/dev/compose.override.yml "$@"
  fi
  docker compose --env-file deploy/dev/.env -f deploy/docker-compose.dev.yml "$@"
}

random() { od -An -tx1 -N24 /dev/urandom | tr -d ' \n'; }

prepare() {
  command -v docker > /dev/null || die "Docker is not installed: https://docs.docker.com/get-docker/"
  docker info > /dev/null 2>&1 || die "Docker is not running."
  docker compose version > /dev/null 2>&1 || die "Docker Compose v2 is required."

  # Local secrets, never committed.
  mkdir -p deploy/dev/certificates deploy/dev/secrets deploy/dev/state deploy/dev/tls/control-plane deploy/dev/tls/gateway-1
  uid=$(id -u)
  gid=$(id -g)
  if [ "$uid" = 0 ]; then
    # nginx refuses to run as root without the right to change users.
    uid=65532 gid=65532
    chown $uid:$gid deploy/dev/state deploy/dev/tls deploy/dev/tls/*
  fi
  if [ ! -f deploy/dev/.env ]; then
    (
      umask 077
      cat > deploy/dev/.env <<EOF
SOAIG_UID=$uid
SOAIG_GID=$gid
SOAIG_ADMIN_TOKEN=$(random)
SOAIG_POSTGRES_PASSWORD=$(random)
EOF
    )
  fi
}

certificates() {
  # Folders made before encryption.key and ca.key existed are completed.
  [ ! -f deploy/dev/tls/gateway-1/tls.crt ] || [ ! -f deploy/dev/tls/control-plane/ca.key ] || return 0
  compose run --rm --no-deps -v "$PWD/deploy/dev/tls:/out" --entrypoint soaigctl gateway \
    certs --dir /out --host control-plane --data-plane gateway-1
}

# Waits until a gateway container holds a configuration.
ready() {
  attempts=60
  until compose exec -T "$1" wget -qO /dev/null http://127.0.0.1:8100/ready 2> /dev/null; do
    attempts=$((attempts - 1))
    [ "$attempts" -gt 0 ] || die "The gateway has no configuration. See ./start.sh logs $1"
    sleep 0.5
  done
}

soaigctl() {
  compose exec -T -e SOAIG_ADMIN_URL=http://control-plane:8001 -e SOAIG_ADMIN_TOKEN gateway soaigctl "$@"
}

start() {
  compose build --quiet gateway control-plane echo
  certificates
  compose up --detach --wait "$@"
  SOAIG_ADMIN_TOKEN=$(sed -n 's/^SOAIG_ADMIN_TOKEN=//p' deploy/dev/.env)
  export SOAIG_ADMIN_TOKEN
}

example() {
  # Only fills an empty workspace: your changes are never overwritten.
  if soaigctl apply --dry-run - < examples/orders.yaml | grep -q '^\(update\|delete\) '; then
    say "The default workspace already has its own configuration, the example is not loaded."
  else
    soaigctl apply - < examples/orders.yaml > /dev/null
  fi
  ready gateway
}

welcome() {
  cat <<EOF

Soaig is running.

  Gateway      http://localhost:${SOAIG_GATEWAY_PORT:-8000}
  Metrics      http://localhost:${SOAIG_STATUS_PORT:-8100}/metrics
EOF
  [ "$1" = standalone ] || cat <<EOF
  Portal       http://localhost:${SOAIG_ADMIN_PORT:-8001}/portal/  (token in deploy/dev/.env)
  Admin API    http://localhost:${SOAIG_ADMIN_PORT:-8001}
EOF
  [ "$1" != obs ] || cat <<EOF
  Prometheus   http://localhost:${SOAIG_PROMETHEUS_PORT:-9090}
  Grafana      http://localhost:${SOAIG_GRAFANA_PORT:-3000}
EOF
  cat <<EOF

Try it:

  curl -H 'X-API-Key: demo-key-do-not-use-in-production' http://localhost:${SOAIG_GATEWAY_PORT:-8000}/orders/42

EOF
}

test_lua() {
  say "== Lua: linter and unit tests"
  compose build --quiet test-lua
  compose run --rm test-lua
}

test_go() {
  say "== Go: unit tests"
  compose build --quiet test-go
  compose run --rm test-go
}

test_mapper() {
  say "== Engine of the plugin data-mapper: linter and unit tests"
  compose build --quiet test-mapper
  compose run --rm test-mapper
}

test_waf() {
  say "== Engine of the plugin waf: linter, unit tests and comparison with Coraza"
  compose build --quiet test-waf
  compose run --rm test-waf
}

# test_files IMAGE: nothing is missing in an image of the gateway.
test_files() {
  # shellcheck source=tests/image.sh
  . tests/image.sh
}

test_stack() {
  say "== Complete stack"
  compose build --quiet test-go
  start gateway control-plane postgres valkey echo
  test_files soaig-gateway:dev
  example
  compose run --rm --use-aliases test-integration
  # shellcheck source=tests/proxies.sh
  . tests/proxies.sh
  # shellcheck source=tests/plugins.sh
  . tests/plugins.sh
  # shellcheck source=tests/costs.sh
  . tests/costs.sh
  # shellcheck source=tests/tls.sh
  . tests/tls.sh
  # shellcheck source=tests/resilience.sh
  . tests/resilience.sh
  # shellcheck source=tests/clusters.sh
  . tests/clusters.sh
  # shellcheck source=tests/enrolment.sh
  . tests/enrolment.sh
  # shellcheck source=tests/signing.sh
  . tests/signing.sh
  # shellcheck source=tests/marketplace.sh
  . tests/marketplace.sh
  # shellcheck source=tests/acme.sh
  . tests/acme.sh
}

test_endurance() {
  say "== Endurance"
  ENDURANCE_SECONDS=${1:-120}
  # One line for each request would fill the disk.
  export SOAIG_ACCESS_LOG=off
  start gateway control-plane postgres valkey echo
  # shellcheck source=tests/endurance.sh
  . tests/endurance.sh
}

test_chaos() {
  say "== Chaos"
  # shellcheck source=tests/chaos.sh
  . tests/chaos.sh
}

# Tests the images named by SOAIG_GATEWAY_IMAGE and SOAIG_CONTROL_PLANE_IMAGE.
test_images() {
  say "== Production images"
  test_files "$SOAIG_GATEWAY_IMAGE"
  compose build --quiet test-go gateway echo
  certificates
  override=tests/compose.release.yml
  compose up --detach --wait gateway control-plane postgres valkey echo
  compose run --rm --use-aliases test-integration
}

# Makes the image of the demonstration out of the production images: the ones of
# SOAIG_GATEWAY_IMAGE and SOAIG_CONTROL_PLANE_IMAGE, or new ones made from the sources.
build_demo() {
  if [ -z "${SOAIG_GATEWAY_IMAGE:-}" ]; then
    SOAIG_GATEWAY_IMAGE=soaig-gateway:local
    docker build --quiet --file docker/gateway.Dockerfile --tag "$SOAIG_GATEWAY_IMAGE" . > /dev/null
  fi
  if [ -z "${SOAIG_CONTROL_PLANE_IMAGE:-}" ]; then
    SOAIG_CONTROL_PLANE_IMAGE=soaig-control-plane:local
    docker build --quiet --file docker/control-plane.Dockerfile --tag "$SOAIG_CONTROL_PLANE_IMAGE" . > /dev/null
  fi
  docker build --quiet --file docker/demo.Dockerfile --tag "$SOAIG_DEMO_IMAGE" --build-arg "GATEWAY_IMAGE=$SOAIG_GATEWAY_IMAGE" \
    --build-arg "CONTROL_PLANE_IMAGE=$SOAIG_CONTROL_PLANE_IMAGE" . > /dev/null
}

# Starts the image named by SOAIG_DEMO_IMAGE, or a new one.
demo() {
  if [ -z "${SOAIG_DEMO_IMAGE:-}" ]; then
    SOAIG_DEMO_IMAGE=soaig-demo:local
    build_demo
  fi
  docker rm --force soaig-demo > /dev/null 2>&1 || true
  docker run --detach --name soaig-demo --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges \
    --memory 768m --pids-limit 200 --publish "127.0.0.1:${SOAIG_DEMO_PORT:-8080}:8080" "$SOAIG_DEMO_IMAGE" > /dev/null
  attempts=60
  until [ "$(docker inspect --format '{{.State.Health.Status}}' soaig-demo)" = healthy ]; do
    attempts=$((attempts - 1))
    [ "$attempts" -gt 0 ] || die "The demonstration does not start. See docker logs soaig-demo"
    sleep 1
  done
}

test_demo() {
  say "== Demonstration"
  compose build --quiet test-go
  demo
  docker run --rm --network container:soaig-demo --volume "$PWD:/src:ro" --env GOFLAGS=-buildvcs=false \
    --entrypoint go soaig-test-go:dev test -count=1 -tags=integration ./tests/demo
  docker rm --force soaig-demo > /dev/null
}

case ${1:-} in
  "")
    prepare
    start gateway control-plane postgres valkey echo
    example
    welcome full
    ;;
  --obs)
    prepare
    start gateway control-plane postgres valkey echo prometheus grafana
    example
    welcome obs
    ;;
  --standalone)
    prepare
    compose build --quiet standalone echo
    compose stop gateway > /dev/null 2>&1 || true
    compose up --detach --wait standalone echo
    ready standalone
    welcome standalone
    ;;
  --demo)
    prepare
    demo
    say "The demonstration runs on http://localhost:${SOAIG_DEMO_PORT:-8080}. To stop it: docker rm --force soaig-demo"
    ;;
  logs)
    shift
    prepare
    compose --profile '*' logs --follow --tail 100 "$@"
    ;;
  test)
    prepare
    case ${2:-all} in
      all) test_lua; test_go; test_waf; test_mapper; test_stack ;;
      lua) test_lua ;;
      go) test_go ;;
      waf) test_waf ;;
      mapper) test_mapper ;;
      stack) test_stack ;;
      images) test_images ;;
      demo) test_demo ;;
      endurance) test_endurance "${3:-}" ;;
      chaos) test_chaos "${3:-}" "${4:-}" ;;
      *) usage >&2; exit 2 ;;
    esac
    say "Tests passed."
    ;;
  stop)
    prepare
    compose --profile '*' down
    ;;
  reset)
    prepare
    printf 'Delete the containers, the database, the certificates and the tokens? [y/N] '
    read -r answer
    case $answer in
      y | Y | yes)
        compose --profile '*' down --volumes
        rm -rf deploy/dev/.env deploy/dev/certificates deploy/dev/state deploy/dev/tls
        ;;
      *) say "Nothing was deleted." ;;
    esac
    ;;
  -h | --help | help) usage ;;
  *)
    usage >&2
    exit 2
    ;;
esac
