#!/bin/sh
# Prepares and starts the gateway. Two modes:
#   SOAIG_CONFIG         a declarative file: standalone, without control plane
#   SOAIG_CONTROL_PLANE  host:port of the control plane, reached by soaig-agent
set -eu

root=/opt/soaig
run=/tmp/soaig
export SOAIG_SNAPSHOT="${SOAIG_SNAPSHOT:-/var/lib/soaig/snapshot.json}"
export SOAIG_GEOIP_DATABASE="${SOAIG_GEOIP_DATABASE:-$root/geoip/country.mmdb}"
export SOAIG_WORKER_CONNECTIONS="${SOAIG_WORKER_CONNECTIONS:-16384}"

die() {
  echo "soaig-gateway: $*" >&2
  exit 2
}

[ -z "${SOAIG_CONFIG:-}" ] || [ -z "${SOAIG_CONTROL_PLANE:-}" ] || die "set SOAIG_CONFIG or SOAIG_CONTROL_PLANE, not both"

# Two descriptors per proxied request.
# dash and busybox have -H and -n, which POSIX leaves out.
# shellcheck disable=SC3045
ulimit -n "$(ulimit -Hn)" 2> /dev/null || true

mkdir -p "$run/logs"
rm -f "$run/control.sock"

# Settings end up in nginx.conf: refuse anything that could add a directive.
setting() {
  case $2 in
    *[!A-Za-z0-9_./:-]*) die "$1 contains a character that is not allowed" ;;
  esac
  printf 's|@%s@|%s|g\n' "$1" "$2"
}

{
  setting SOAIG_WORKERS "${SOAIG_WORKERS:-auto}"
  setting SOAIG_LOG_LEVEL "${SOAIG_LOG_LEVEL:-notice}"
  setting SOAIG_WORKER_CONNECTIONS "$SOAIG_WORKER_CONNECTIONS"
  setting SOAIG_UPSTREAM_KEEPALIVE "${SOAIG_UPSTREAM_KEEPALIVE:-1024}"
  setting SOAIG_COUNTERS_SIZE "${SOAIG_COUNTERS_SIZE:-64m}"
  setting SOAIG_METRICS_SIZE "${SOAIG_METRICS_SIZE:-16m}"
  setting SOAIG_BODY_SIZE_CEILING "${SOAIG_BODY_SIZE_CEILING:-100m}"
  setting SOAIG_HTTP_PORT "${SOAIG_HTTP_PORT:-8000}"
  setting SOAIG_STATUS_PORT "${SOAIG_STATUS_PORT:-8100}"
  case ${SOAIG_ACCESS_LOG:-on} in
    on) echo 's|@SOAIG_ACCESS_LOG@|/dev/stdout soaig|' ;;
    off) echo 's|@SOAIG_ACCESS_LOG@|off|' ;;
    *) die "SOAIG_ACCESS_LOG must be on or off" ;;
  esac
} > "$run/settings.sed"
sed -f "$run/settings.sed" "$root/dataplane/nginx/nginx.conf.template" > "$run/nginx.conf"

# HTTPS, when a certificate is given. SOAIG_CERTIFICATES_DIR adds others, by host.
: > "$run/tls.conf"
if [ -n "${SOAIG_TLS_CERTIFICATE:-}" ]; then
  [ -r "$SOAIG_TLS_CERTIFICATE" ] || die "cannot read SOAIG_TLS_CERTIFICATE"
  [ -r "${SOAIG_TLS_KEY:-}" ] || die "cannot read SOAIG_TLS_KEY"
  setting x "$SOAIG_TLS_CERTIFICATE$SOAIG_TLS_KEY${SOAIG_HTTPS_PORT:-8443}" > /dev/null
  cat > "$run/tls.conf" <<EOF
listen ${SOAIG_HTTPS_PORT:-8443} ssl reuseport backlog=16384;
ssl_certificate $SOAIG_TLS_CERTIFICATE;
ssl_certificate_key $SOAIG_TLS_KEY;
ssl_protocols TLSv1.2 TLSv1.3;
ssl_session_cache shared:soaig_tls:10m;
ssl_session_timeout 1d;
ssl_session_tickets off;
ssl_certificate_by_lua_block { require("soaig.runtime").certificate() }
EOF
elif [ -n "${SOAIG_CERTIFICATES_DIR:-}" ]; then
  die "SOAIG_CERTIFICATES_DIR needs a default certificate in SOAIG_TLS_CERTIFICATE"
fi

# Letters are only allowed in IPv6, so that a name such as cafe.de is not an address.
is_ip() {
  case $1 in
    *[!0-9A-Fa-f.:/]*) return 1 ;;
    *:*) return 0 ;;
    *[!0-9./]*) return 1 ;;
  esac
}

# Addresses of the load balancers whose X-Forwarded-For and X-Forwarded-Proto
# can be believed.
: > "$run/realip.conf"
: > "$run/trusted-proxies.conf"
if [ -n "${SOAIG_TRUSTED_PROXIES:-}" ]; then
  for address in $(echo "$SOAIG_TRUSTED_PROXIES" | tr ',' ' '); do
    setting SOAIG_TRUSTED_PROXIES "$address" > /dev/null
    echo "set_real_ip_from $address;" >> "$run/realip.conf"
    # nginx resolves a name for the directive above, but not for the list of the schemes.
    if is_ip "$address"; then
      echo "$address 1;" >> "$run/trusted-proxies.conf"
    else
      echo "soaig-gateway: X-Forwarded-Proto is only believed from an IP address, not from $address" >&2
    fi
  done
  printf 'real_ip_header X-Forwarded-For;\nreal_ip_recursive on;\n' >> "$run/realip.conf"
fi

if [ -n "${SOAIG_CONFIG:-}" ]; then
  # Your own plugins are in /etc/soaig/plugins/<name>.
  [ ! -d /etc/soaig/plugins ] || export SOAIG_PLUGINS_DIR=/etc/soaig/plugins
  soaigctl compile --output "$SOAIG_SNAPSHOT" "$SOAIG_CONFIG"
elif [ -n "${SOAIG_CONTROL_PLANE:-}" ]; then
  # The gateway serves its last configuration whether or not the agent runs.
  (while true; do
    soaig-agent || true
    sleep 2
  done) &
else
  echo "soaig-gateway: no SOAIG_CONFIG nor SOAIG_CONTROL_PLANE, using $SOAIG_SNAPSHOT as is" >&2
fi

# Runs a process beside nginx: engine NAME COMMAND... A plugin writes in NAME.start when
# a configuration uses it: until then, the process takes no memory. It only computes:
# under load, the gateway comes first.
engine() {
  start="$run/$1.start"
  shift
  rm -f "$start"
  mkfifo "$start"
  # Opened before the gateway starts, so that what it writes waits for its reader.
  exec 3<> "$start"
  (
    read -r _ <&3
    rm -f "$start"
    exec 3>&-
    while true; do
      nice -n 5 "$@" || true
      sleep 1
    done
  ) &
  exec 3>&-
}
engine waf soaig-waf "$run/waf.sock" "$root/waf-rules"
engine mapper soaig-mapper serve "$run/mapper.sock"

if [ -n "${SOAIG_WATCH:-}" ]; then
  # shellcheck disable=SC2016
  (soaig-watch "$SOAIG_WATCH" sh -c '[ ! -s /tmp/soaig/nginx.pid ] || kill -HUP "$(cat /tmp/soaig/nginx.pid)"') &
fi

# Becomes PID 1, so that signals reach nginx.
exec openresty -p "$run" -c "$run/nginx.conf" -g 'daemon off;'
