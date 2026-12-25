# shellcheck shell=sh
# Starts gateways with different versions and ciphers of TLS, and connects to them.
# Sourced by "./start.sh test", which defines uid and gid, the owner
# of the certificates.

tls_gateway=
trap '[ -z "$tls_gateway" ] || docker rm --force "$tls_gateway" > /dev/null' EXIT

# secured <setting>...: starts a gateway with these settings.
secured() {
  [ -z "$tls_gateway" ] || docker rm --force "$tls_gateway" > /dev/null
  settings=
  for setting in "$@"; do
    settings="$settings --env $setting"
  done
  # The settings must be split into words.
  # shellcheck disable=SC2086
  tls_gateway=$(docker run --detach --user "$uid:$gid" --volume "$PWD/deploy/dev/tls/gateway-1:/etc/soaig/tls:ro" \
    --env SOAIG_TLS_CERTIFICATE=/etc/soaig/tls/tls.crt --env SOAIG_TLS_KEY=/etc/soaig/tls/tls.key \
    $settings soaig-gateway:dev)
  attempts=40
  until docker exec "$tls_gateway" wget -qO /dev/null http://127.0.0.1:8100/health 2> /dev/null; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the gateway does not start with $*" >&2
      docker logs --tail 20 "$tls_gateway" >&2
      exit 1
    fi
    sleep 0.5
  done
}

# negotiates <option of openssl s_client>...: prints what the client obtains, such as
# "TLSv1.3 TLS_AES_128_GCM_SHA256", or "refused". The client accepts everything.
negotiates() {
  docker exec "$tls_gateway" sh -c '/usr/local/openresty/openssl3/bin/openssl s_client -connect 127.0.0.1:8443 "$@" < /dev/null 2> /dev/null' - "$@" \
    | sed -n 's/^New, \(TLSv[0-9.]*\), Cipher is \(.*\)/\1 \2/p' | grep . || echo refused
}

# expects <wanted> <option>...
expects() {
  wanted=$1
  shift
  obtained=$(negotiates "$@")
  case $obtained in
    $wanted) ;;
    *)
      echo "FAILED: a client with $* gets $obtained, want $wanted" >&2
      exit 1
      ;;
  esac
}

# rejects <text of the error> <setting>...
rejects() {
  wanted=$1
  shift
  if answer=$(docker run --rm --user "$uid:$gid" --volume "$PWD/deploy/dev/tls/gateway-1:/etc/soaig/tls:ro" \
    --env SOAIG_TLS_CERTIFICATE=/etc/soaig/tls/tls.crt --env SOAIG_TLS_KEY=/etc/soaig/tls/tls.key \
    --env "$1" soaig-gateway:dev 2>&1) || ! printf '%s' "$answer" | grep -qF "$wanted"; then
    echo "FAILED: the gateway accepts $1, or does not say why: $answer" >&2
    exit 1
  fi
}

secured
expects refused -tls1 -cipher ALL:@SECLEVEL=0
expects refused -tls1_1 -cipher ALL:@SECLEVEL=0
expects refused -tls1_2 -cipher ECDHE-ECDSA-AES128-SHA256:ECDHE-RSA-AES128-SHA256:AES128-GCM-SHA256
expects 'TLSv1.2 ECDHE-*-AES128-GCM-SHA256' -tls1_2 -cipher ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256
expects 'TLSv1.3 *' -tls1_3
echo "ok: old versions and weak ciphers of TLS are refused by default"

secured SOAIG_TLS_MIN_VERSION=1.3
expects refused -tls1_2
expects 'TLSv1.3 *' -tls1_3
echo "ok: a gateway accepts TLS 1.3 alone"

secured SOAIG_TLS_CIPHERS=TLS_AES_256_GCM_SHA384,ECDHE-ECDSA-AES256-GCM-SHA384,ECDHE-RSA-AES256-GCM-SHA384
expects refused -tls1_2 -cipher ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256
expects 'TLSv1.2 ECDHE-*-AES256-GCM-SHA384' -tls1_2
expects refused -tls1_3 -ciphersuites TLS_AES_128_GCM_SHA256
expects 'TLSv1.3 TLS_AES_256_GCM_SHA384' -tls1_3
echo "ok: a gateway accepts the listed ciphers alone"

secured SOAIG_HTTPS=off
expects refused -tls1_3
secured SOAIG_TLS_CERTIFICATE= SOAIG_HTTPS=on
expects 'TLSv1.3 *' -tls1_3
rejects 'must be on or off' SOAIG_HTTPS=yes
echo "ok: a gateway serves HTTPS without a default certificate, or not at all"

rejects 'must be 1.2 or 1.3' SOAIG_TLS_MIN_VERSION=1.0
rejects 'AES128-SHA is unknown or too weak' SOAIG_TLS_CIPHERS=TLS_AES_128_GCM_SHA256,AES128-SHA
rejects 'ALL is unknown or too weak' SOAIG_TLS_CIPHERS=ALL
rejects 'needs a cipher of TLS 1.3' SOAIG_TLS_CIPHERS=ECDHE-RSA-AES128-GCM-SHA256
rejects 'has no cipher of TLS 1.2' SOAIG_TLS_CIPHERS=TLS_AES_128_GCM_SHA256
echo "ok: a gateway does not start with a weak setting of TLS"

docker rm --force "$tls_gateway" > /dev/null
tls_gateway=
trap - EXIT
