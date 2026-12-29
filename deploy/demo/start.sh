#!/bin/sh
# Starts the demonstration in one container: PostgreSQL, the control plane, a gateway,
# then the front door, which also plays the sample API.
# Everything is new at each start, the secrets included.
set -eu

here=/opt/demo
run=/tmp/demo
umask 077
rm -rf "$run" /tmp/soaig
mkdir -p "$run/logs"

random() { od -An -tx1 -N32 /dev/urandom | tr -d ' \n'; }

# Waits until a command succeeds.
until_ready() {
  attempts=120
  until "$@" > /dev/null 2>&1; do
    attempts=$((attempts - 1))
    [ "$attempts" -gt 0 ] || { echo "demo: no answer: $*" >&2; exit 1; }
    sleep 0.5
  done
}

# The addresses that nginx may believe, such as the ones of a proxy that ends TLS.
trust_proxies() {
  for address in $(echo "${DEMO_TRUSTED_PROXIES:-}" | tr ',' ' '); do
    case $address in
      *[!0-9A-Fa-f.:/]*) echo "demo: DEMO_TRUSTED_PROXIES holds addresses, not \"$address\"" >&2; exit 2 ;;
    esac
    echo "set_real_ip_from $address;"
  done > "$run/trusted-proxies.conf"
}

database() {
  initdb --pgdata "$run/database" --username soaig --auth trust --no-sync > /dev/null 2>&1
  # Only a socket, in a folder that nobody else reads. The data does not outlive the container.
  postgres -D "$run/database" -k "$run" -c listen_addresses= -c fsync=off -c full_page_writes=off \
    -c shared_buffers=32MB -c max_connections=30 -c log_min_messages=panic > /dev/null 2>&1 &
  until_ready pg_isready -h "$run" -U soaig -d postgres
}

control_plane() {
  soaigctl certs --dir "$run/tls" --host localhost --data-plane demo > /dev/null
  # The token of the administrator stays in this process and in the control plane.
  SOAIG_ADMIN_TOKEN=$(random)
  SOAIG_DATABASE_URL="postgres://soaig@/postgres?host=$run" SOAIG_ADMIN_TOKEN=$SOAIG_ADMIN_TOKEN \
    SOAIG_ADMIN_LISTEN=127.0.0.1:8001 SOAIG_SYNC_LISTEN=127.0.0.1:8005 \
    SOAIG_TLS_DIR="$run/tls/control-plane" SOAIG_UPDATE_CHECK=off \
    SOAIG_MARKETPLACE="$here/marketplace" soaig-control-plane > /dev/null &
  until_ready wget -qO- http://127.0.0.1:8001/readyz
}

gateway() {
  # Only the front door can tell the address of a visitor, which it hides.
  SOAIG_CONTROL_PLANE=localhost:8005 SOAIG_TLS_DIR="$run/tls/demo" SOAIG_SNAPSHOT="$run/snapshot.json" \
    SOAIG_TRUSTED_PROXIES=127.0.0.1 SOAIG_WORKERS=1 SOAIG_WORKER_CONNECTIONS=2048 SOAIG_COUNTERS_SIZE=8m \
    SOAIG_METRICS_SIZE=4m SOAIG_ACCESS_LOG=off SOAIG_LOG_LEVEL=crit soaig-gateway &
  until_ready wget -qO- http://127.0.0.1:8100/ready
}

trap 'exit 0' TERM INT
trust_proxies
database
control_plane
SOAIG_ADMIN_TOKEN=$SOAIG_ADMIN_TOKEN "$here/seed.sh" > "$run/viewer.conf"
unset SOAIG_ADMIN_TOKEN
gateway
openresty -p "$run" -c "$here/nginx.conf" -g 'daemon off;' &
until_ready wget -qO- http://127.0.0.1:8080/healthz
echo "The demonstration runs on port 8080."

# Docker starts the container again, as new, when a part stops or at the end of its life.
if [ -n "${DEMO_LIFETIME:-}" ]; then
  sleep "$DEMO_LIFETIME" &
fi
# POSIX leaves -n out, BusyBox has it.
# shellcheck disable=SC3045
wait -n
echo "The demonstration stops."
