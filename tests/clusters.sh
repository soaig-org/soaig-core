# shellcheck shell=sh
# Runs a second gateway, in a cluster, and checks that it only receives the
# workspaces of its cluster. Sourced by "./start.sh test", which defines compose.

# The gateway image has no client that can send PUT. The request must stay open
# until the answer, or the control plane drops it.
admin_call() {
  compose exec -T -e SOAIG_ADMIN_TOKEN gateway sh -c '
    { printf "%s %s HTTP/1.0\r\nAuthorization: Bearer %s\r\nContent-Length: %s\r\n\r\n%s" \
      "$1" "$2" "$SOAIG_ADMIN_TOKEN" "${#3}" "$3"; sleep 1; } | nc -w 5 control-plane 8001' - "$@"
}

in_cluster() {
  docker exec "$clustered" "$@"
}

serves() {
  in_cluster wget -qO /dev/null "http://127.0.0.1:8000$1" 2> /dev/null
}

failed() {
  echo "FAILED: $1" >&2
  docker logs --tail 20 "$clustered" >&2
  docker rm --force "$clustered" > /dev/null
  exit 1
}

wait_for() {
  attempts=30
  until eval "$2"; do
    attempts=$((attempts - 1))
    [ "$attempts" -gt 0 ] || failed "$1"
    sleep 1
  done
  echo "ok: $1"
}

compose run --rm --no-deps -v "$PWD/deploy/dev/tls:/out" --entrypoint soaigctl gateway certs --dir /out --cluster payments
admin_call POST /v1/workspaces '{"name":"payments"}' > /dev/null
soaigctl apply - > /dev/null <<'EOF'
format: soaig/v1
workspace: payments
services: [{ name: echo, host: echo, port: 8080 }]
routes: [{ name: payments, service: echo, paths: [/payments] }]
EOF

clustered=$(compose run --detach --no-deps -e SOAIG_CLUSTER=payments -e SOAIG_SNAPSHOT=/tmp/snapshot.json \
  -e SOAIG_TLS_DIR=/etc/soaig/cluster -v "$PWD/deploy/dev/tls/payments:/etc/soaig/cluster:ro" gateway)

wait_for "a cluster that nobody declared is listed" 'admin_call GET /v1/clusters | grep -q "\"payments\""'
wait_for "its gateway is ready, with an empty configuration" 'in_cluster wget -qO /dev/null http://127.0.0.1:8100/ready 2> /dev/null'
! serves /payments || failed "it serves a workspace that nobody gave it"

admin_call PUT /v1/clusters/payments '{"workspaces":["payments"]}' | grep -q " 200 OK" || failed "the cluster is not saved"
wait_for "a cluster serves its workspace" 'serves /payments'
in_cluster wget -qO /dev/null --header 'X-API-Key: demo-key-do-not-use-in-production' http://127.0.0.1:8000/orders/1 2> /dev/null &&
  failed "a cluster serves the workspace of another"
in_cluster grep -q orders /tmp/snapshot.json && failed "a cluster holds the workspace of another"
echo "ok: a cluster receives nothing else"

compose run --rm --no-deps -v "$PWD/deploy/dev/tls:/out" --entrypoint soaigctl gateway certs --dir /out --revoke payments
wait_for "a revoked cluster is cut off" 'docker logs "$clustered" 2>&1 | grep -q "the certificate is revoked"'
serves /payments || failed "a revoked cluster stops serving"
echo "ok: a revoked cluster serves what it has"
docker rm --force "$clustered" > /dev/null

# The next run starts from the same state.
admin_call PUT /v1/clusters/payments '{"workspaces":[]}' > /dev/null
printf 'format: soaig/v1\nworkspace: payments\nservices:\nroutes:\n' | soaigctl apply - > /dev/null
admin_call DELETE /v1/workspaces/payments '' | grep -q " 204 " || { echo "FAILED: the workspace is not deleted" >&2; exit 1; }
