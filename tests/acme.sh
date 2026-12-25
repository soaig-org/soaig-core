# shellcheck shell=sh
# Obtains a certificate from an authority that speaks ACME, as Let's Encrypt does, and
# renews it. Sourced by "./start.sh test", after tests/clusters.sh, which defines
# admin_call.

# The gateway plays the host of the workspace on the network of the containers.
acme_host=acme.test
acme_ca=deploy/dev/tls/control-plane/pebble.pem

compose up --detach pebble
compose cp pebble:/test/certs/pebble.minica.pem "$acme_ca"
chmod a+r "$acme_ca"
export SOAIG_TEST_AUTHORITY=/etc/soaig/tls/pebble.pem
start gateway control-plane

# signed <serial that is not wanted>: prints the serial of the certificate that the
# gateway serves, if the authority signed it.
signed() {
  compose exec -T gateway sh -c '/usr/local/openresty/openssl3/bin/openssl s_client -connect 127.0.0.1:8443 -servername "$1" < /dev/null 2> /dev/null |
    /usr/local/openresty/openssl3/bin/openssl x509 -noout -issuer -serial' - "$acme_host" 2> /dev/null |
    sed -n '/Pebble/{n;s/serial=//p;}' | grep -vFx "${1:-none}"
}

wait_for_signature() {
  attempts=90
  until serial=$(signed "$1"); do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: $2" >&2
      admin_call GET /v1/workspaces/acme/certificates '' >&2
      compose logs --tail 20 control-plane pebble >&2
      exit 1
    fi
    sleep 1
  done
}

admin_call POST /v1/workspaces "{\"name\":\"acme\",\"hosts\":[\"$acme_host\"],\"automatic_certificates\":true}" | grep -q " 201 Created" || {
  echo "FAILED: the workspace is not created" >&2
  exit 1
}
wait_for_signature none "the gateway does not serve a certificate of the authority"
echo "ok: a workspace obtains its certificate from an authority"

# Another authority signs again, at once: the control plane asks it with its own account.
export SOAIG_ACME_DIRECTORY="https://pebble:14000/dir?other"
start gateway control-plane
wait_for_signature "$serial" "the control plane does not ask for another certificate"
echo "ok: the gateway follows a new certificate without a restart"

admin_call DELETE /v1/workspaces/acme '' > /dev/null
unset SOAIG_ACME_DIRECTORY SOAIG_TEST_AUTHORITY
compose rm --force --stop pebble
rm "$acme_ca"
start gateway control-plane
