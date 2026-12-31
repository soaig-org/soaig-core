#!/bin/sh
# Prepares and starts the gateway. Two modes:
#   SOAIG_CONFIG         a declarative file: standalone, without control plane
#   SOAIG_CONTROL_PLANE  host:port of the control plane, reached by soaig-agent
set -eu

root=/opt/soaig
run=/tmp/soaig
export SOAIG_SNAPSHOT="${SOAIG_SNAPSHOT:-/var/lib/soaig/snapshot.json}"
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
  setting SOAIG_CACHE_SIZE "${SOAIG_CACHE_SIZE:-64m}"
  setting SOAIG_COUNTERS_SIZE "${SOAIG_COUNTERS_SIZE:-64m}"
  setting SOAIG_METRICS_SIZE "${SOAIG_METRICS_SIZE:-16m}"
  setting SOAIG_BODY_SIZE_CEILING "${SOAIG_BODY_SIZE_CEILING:-100m}"
  setting SOAIG_HTTP_PORT "${SOAIG_HTTP_PORT:-8000}"
  setting SOAIG_STATUS_PORT "${SOAIG_STATUS_PORT:-8100}"
  case ${SOAIG_ACCESS_LOG:-on} in
    # Several lines at once: a write for each request costs a sixth of the throughput. The
    # workers share a pipe, where a write of 4 KB at most is never cut by another one.
    on) echo 's|@SOAIG_ACCESS_LOG@|/dev/stdout soaig buffer=4k flush=1s|' ;;
    off) echo 's|@SOAIG_ACCESS_LOG@|off|' ;;
    *) die "SOAIG_ACCESS_LOG must be on or off" ;;
  esac
} > "$run/settings.sed"
sed -f "$run/settings.sed" "$root/dataplane/nginx/nginx.conf.template" > "$run/nginx.conf"

# usable <version> <name>: OpenSSL has this cipher for this version of TLS, and it gives
# forward secrecy. Old versions, and words such as ALL, are never usable.
usable() {
  known=$(/usr/local/openresty/openssl3/bin/openssl ciphers -s "-tls$1" 'ECDHE+HIGH:!aNULL:!PSK')
  case ":$known:" in
    *":$2:"*) return 0 ;;
    *) return 1 ;;
  esac
}

# The versions and the ciphers that the clients may use. The default ones are those of
# the "intermediate" configuration of https://docs.tlsref.org, which Mozilla started.
tls_policy() {
  case ${SOAIG_TLS_MIN_VERSION:-1.2} in
    1.2) versions="TLSv1.2 TLSv1.3" ;;
    1.3) versions="TLSv1.3" ;;
    *) die "SOAIG_TLS_MIN_VERSION must be 1.2 or 1.3" ;;
  esac
  ciphers=
  suites=
  for cipher in $(echo "${SOAIG_TLS_CIPHERS:-$default_ciphers}" | tr ',:' '  '); do
    if usable 1_3 "$cipher"; then
      suites="$suites:$cipher"
    elif usable 1_2 "$cipher"; then
      ciphers="$ciphers:$cipher"
    else
      die "SOAIG_TLS_CIPHERS: $cipher is unknown or too weak"
    fi
  done
  [ -n "$suites" ] || die "SOAIG_TLS_CIPHERS needs a cipher of TLS 1.3, such as TLS_AES_256_GCM_SHA384"
  [ -n "$ciphers" ] || [ "$versions" = TLSv1.3 ] \
    || die "SOAIG_TLS_CIPHERS has no cipher of TLS 1.2: add one, or set SOAIG_TLS_MIN_VERSION to 1.3"
  tls_groups
  echo "ssl_protocols $versions;"
  # The gateway chooses, except for a client that prefers ChaCha20: it has no hardware for AES.
  echo "ssl_prefer_server_ciphers on;"
  echo "ssl_conf_command Options PrioritizeChaCha;"
  echo "ssl_conf_command Ciphersuites ${suites#:};"
  [ -z "$ciphers" ] || echo "ssl_ciphers ${ciphers#:};"
}

# The groups of the key exchange. A client that knows a hybrid with ML-KEM always uses it,
# even when that costs one more round trip: what is recorded today stays secret when a
# quantum computer exists. Among the others, the one that the client expects goes first.
tls_groups() {
  hybrids=
  classics=
  for group in $(echo "${SOAIG_TLS_GROUPS:-$default_groups}" | tr ',:' '  '); do
    case $group in
      X25519MLKEM768 | SecP256r1MLKEM768 | SecP384r1MLKEM1024) hybrids="$hybrids:$group" ;;
      X25519 | X448 | secp256r1 | secp384r1 | secp521r1) classics="$classics:$group" ;;
      *) die "SOAIG_TLS_GROUPS: $group is unknown or too weak" ;;
    esac
  done
  [ -n "$classics" ] || [ "$versions" = TLSv1.3 ] \
    || die "SOAIG_TLS_GROUPS has no group for TLS 1.2: add one such as secp384r1, or set SOAIG_TLS_MIN_VERSION to 1.3"
  groups=${hybrids#:}/${classics#:}
  groups=${groups#/}
  echo "ssl_ecdh_curve ${groups%/};"
}

default_groups=X25519MLKEM768,SecP384r1MLKEM1024,X25519,secp256r1,X448,secp384r1,secp521r1

default_ciphers=TLS_AES_128_GCM_SHA256,TLS_AES_256_GCM_SHA384,TLS_CHACHA20_POLY1305_SHA256
default_ciphers=$default_ciphers,ECDHE-ECDSA-AES128-GCM-SHA256,ECDHE-RSA-AES128-GCM-SHA256
default_ciphers=$default_ciphers,ECDHE-ECDSA-AES256-GCM-SHA384,ECDHE-RSA-AES256-GCM-SHA384
default_ciphers=$default_ciphers,ECDHE-ECDSA-CHACHA20-POLY1305,ECDHE-RSA-CHACHA20-POLY1305

# default_certificate: makes the one that a client receives for a host without certificate.
# No client trusts it, and it changes at each start.
default_certificate() {
  (
    umask 077
    /usr/local/openresty/openssl3/bin/openssl req -config /dev/null -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
      -subj /CN=soaig-gateway -days 3650 -keyout "$run/default.key" -out "$run/default.crt" 2> /dev/null
  ) || die "cannot make the default certificate"
}

# HTTPS, by default when a certificate is given. Others come by host from
# SOAIG_CERTIFICATES_DIR and from the workspaces of the control plane.
[ -z "${SOAIG_TLS_CERTIFICATE:-}" ] || SOAIG_HTTPS="${SOAIG_HTTPS:-on}"
export SOAIG_HTTPS="${SOAIG_HTTPS:-off}"
: > "$run/tls.conf"
case $SOAIG_HTTPS in
  on)
    if [ -z "${SOAIG_TLS_CERTIFICATE:-}" ]; then
      default_certificate
      SOAIG_TLS_CERTIFICATE=$run/default.crt SOAIG_TLS_KEY=$run/default.key
    fi
    [ -r "$SOAIG_TLS_CERTIFICATE" ] || die "cannot read SOAIG_TLS_CERTIFICATE"
    [ -r "${SOAIG_TLS_KEY:-}" ] || die "cannot read SOAIG_TLS_KEY"
    setting x "$SOAIG_TLS_CERTIFICATE$SOAIG_TLS_KEY${SOAIG_HTTPS_PORT:-8443}" > /dev/null
    tls_policy > "$run/tls.conf"
    cat >> "$run/tls.conf" <<EOF
listen ${SOAIG_HTTPS_PORT:-8443} ssl reuseport backlog=16384;
ssl_certificate $SOAIG_TLS_CERTIFICATE;
ssl_certificate_key $SOAIG_TLS_KEY;
ssl_session_cache shared:soaig_tls:10m;
ssl_session_timeout 1d;
ssl_session_tickets off;
ssl_certificate_by_lua_block { require("soaig.runtime").certificate() }
EOF
    ;;
  off) [ -z "${SOAIG_CERTIFICATES_DIR:-}" ] || die "SOAIG_CERTIFICATES_DIR needs SOAIG_HTTPS=on, or a default certificate" ;;
  *) die "SOAIG_HTTPS must be on or off" ;;
esac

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
  # Your own plugins, and those of the marketplace, are in /etc/soaig/plugins/<name>.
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

# Opened before the gateway starts, so that what it writes waits for its reader.
rm -f "$run/engines"
mkfifo "$run/engines"
exec 3<> "$run/engines"
soaig-engines "$run" <&3 3>&- &
exec 3>&-

if [ -n "${SOAIG_WATCH:-}" ]; then
  # shellcheck disable=SC2016
  (soaig-watch "$SOAIG_WATCH" sh -c '[ ! -s /tmp/soaig/nginx.pid ] || kill -HUP "$(cat /tmp/soaig/nginx.pid)"') &
fi

# The allocator of musl returns memory to the kernel and asks for it again for many
# connections of TLS. Without this library, as in the image of soaig-demo, nginx uses musl.
export LD_PRELOAD=/usr/lib/libjemalloc.so.2

# Becomes PID 1, so that signals reach nginx.
exec openresty -p "$run" -c "$run/nginx.conf" -g 'daemon off;'
