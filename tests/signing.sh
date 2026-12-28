# shellcheck shell=sh
# Replaces the key that signs the configurations, while a gateway serves and another one is
# away. Sourced by "./start.sh test", after tests/clusters.sh, which defines wait_for.

issue() { compose run --rm --no-deps -v "$PWD/deploy/dev/tls:/out" --entrypoint soaigctl gateway "$@"; }

# "soaigctl certs" made the files of this stack: the key changes beside its authority.
change_signing_key() {
  issue rotate-signing-key "$@" /out/authority/signing.key
  issue certs --dir /out --host control-plane
  compose restart control-plane
  compose up --detach --wait control-plane
}

publish_route() {
  soaigctl apply - > /dev/null <<EOF
format: soaig/v1
workspace: signing
services: [{ name: echo, host: echo, port: 8080 }]
routes: [{ name: signing, service: echo, paths: [/$1] }]
EOF
}

answers() { compose exec -T gateway wget -qO /dev/null "http://127.0.0.1:8000$1" 2> /dev/null; }

admin_call POST /v1/workspaces '{"name":"signing"}' > /dev/null
SOAIG_JOIN_TOKEN=$(soaigctl join-token away)
export SOAIG_JOIN_TOKEN
# Unlike /tmp, this folder is still there when the gateway comes back.
compose exec -T gateway mkdir -p /var/lib/soaig/away
clustered=$(compose run --detach --no-deps -e SOAIG_JOIN_TOKEN -e SOAIG_SNAPSHOT=/var/lib/soaig/away/snapshot.json \
  -e SOAIG_TLS_DIR=/nowhere gateway)
unset SOAIG_JOIN_TOKEN
publish_route before
wait_for "two gateways serve what the first key signed" 'answers /before && serves /before'
docker stop "$clustered" > /dev/null

change_signing_key
publish_route during
wait_for "a gateway accepts a new key" 'answers /during'
docker start "$clustered" > /dev/null
wait_for "so does one that was away" 'serves /during'

change_signing_key --finish
publish_route after
wait_for "they do not need the previous key any more" 'answers /after && serves /after'

# The next run starts from the same state.
# The file of the gateway still held the first key.
issue certs --dir /out --data-plane gateway-1
docker rm --force "$clustered" > /dev/null
compose exec -T gateway rm -r /var/lib/soaig/away
soaigctl remove-gateway away > /dev/null
printf 'format: soaig/v1\nworkspace: signing\nservices:\nroutes:\n' | soaigctl apply - > /dev/null
admin_call DELETE /v1/workspaces/signing '' | grep -q " 204 " || { echo "FAILED: the workspace is not deleted" >&2; exit 1; }
