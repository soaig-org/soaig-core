# shellcheck shell=sh
# Installs a plugin with the control plane, from a folder that plays the marketplace, and
# checks that the gateway runs it without a restart. Sourced by "./start.sh test", after
# tests/clusters.sh, which defines admin_call.

# shellcheck source=tests/market.sh
. tests/market.sh
for version in 9.0.0 9.1.0; do
  cp -R plugins/mock "$market/mock-$version"
  set_version "$market/mock-$version" "$version"
done
echo 'error("this version does not start")' > "$market/mock-9.1.0/handler.lua"
# This one has a program.
for version in 1.0.0 1.1.0; do
  cp -R tests/plugins/inspector "$market/inspector-$version"
  set_version "$market/inspector-$version" "$version"
done
chmod -R a+rwX "$market"
mock=$(published mock 9.1.0 9.0.0)
inspector=$(published inspector 1.1.0 1.0.0)
open_market "$mock" "$inspector"

runs() {
  compose exec -T gateway wget -qO - http://127.0.0.1:8100/status 2> /dev/null | grep -q "\"mock\":\"$1\""
}

wait_for_mock() {
  attempts=30
  until runs "$1"; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the gateway does not run the version $1 of the plugin" >&2
      compose logs --tail 20 gateway control-plane >&2
      exit 1
    fi
    sleep 1
  done
}

bundled=$(sed -n 's/^version: //p' plugins/mock/plugin.yaml)
start gateway control-plane
wait_for_mock "$bundled"
install() {
  answer=$(admin_call PUT "/v1/installed-plugins/$1" "{\"version\":\"$2\"}")
  case $answer in
    *" 200 OK"*) ;;
    *)
      echo "FAILED: the plugin is not installed: $answer" >&2
      exit 1
      ;;
  esac
}

install mock 9.0.0
wait_for_mock 9.0.0
echo "ok: the gateway runs a plugin that the control plane installed"

compose pause control-plane
compose restart gateway
wait_for_mock 9.0.0
compose unpause control-plane
echo "ok: the plugin stays after a restart without the control plane"

# The control plane sends the version that does not start again after each restart.
refusals() {
  compose logs --no-log-prefix gateway | grep -c "this version does not start" || true
}

wait_for_refusal() {
  attempts=30
  until [ "$(refusals)" -gt "$1" ]; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the gateway does not refuse the version that does not start" >&2
      exit 1
    fi
    sleep 1
  done
}

before=$(refusals)
install mock 9.1.0
wait_for_refusal "$before"
for _ in 1 2 3; do
  before=$(refusals)
  compose restart gateway
  wait_for_refusal "$before"
  wait_for_mock 9.0.0
done
echo "ok: the gateway keeps its configuration when it restarts during a refusal"

admin_call DELETE /v1/installed-plugins/mock '' > /dev/null
wait_for_mock "$bundled"
echo "ok: the plugin of the image comes back"

# engines: the versions of the inspector whose program runs.
engines() {
  compose exec -T gateway ps -o args | sed -n 's|.*/inspector-\([0-9.]*\)-[0-9a-f]*/engine.conf$|\1|p' | tr '\n' ' '
}

# wait_for_engines VERSIONS
wait_for_engines() {
  attempts=60
  until [ "$(engines)" = "$1" ]; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the programs of the plugin that run are not '$1'" >&2
      compose exec -T gateway ps >&2
      exit 1
    fi
    sleep 1
  done
}

# inspects STATUS BODY: what the gateway answers to this body.
inspects() {
  attempts=20
  until compose exec -T gateway wget -S -qO /dev/null --header 'X-API-Key: demo-key-do-not-use-in-production' \
    --post-data "$2" http://127.0.0.1:8000/orders/1 2>&1 | grep -q "HTTP/1.1 $1 "; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the gateway does not answer $1 to $2" >&2
      exit 1
    fi
    sleep 1
  done
}

wait_for_engines ''
install inspector 1.0.0
# soaigctl would refuse a plugin that is not on its machine.
admin_call PUT /v1/workspaces/default/config "$({
  cat examples/orders.yaml
  echo '  - { name: inspector, plugin: inspector, route: orders }'
})" > /dev/null
wait_for_engines '1.0.0 '
inspects 200 'two apples'
inspects 403 "1' OR '1'='1"
echo "ok: the program of a package starts with the first route that needs it"

# shellcheck disable=SC2016 # the container expands it

compose exec -T gateway sh -c 'kill -9 $(pgrep -f "[e]ngine.conf")'
inspects 403 "1' OR '1'='1"
echo "ok: the program starts again after a crash"

install inspector 1.1.0
wait_for_engines '1.1.0 '
inspects 403 "1' OR '1'='1"
echo "ok: the program of the new version runs, and the previous one stops"

soaigctl apply - < examples/orders.yaml > /dev/null
wait_for_engines ''
admin_call DELETE /v1/installed-plugins/inspector '' | grep -q ' 204 ' || { echo "FAILED: the inspector stays" >&2; exit 1; }
echo "ok: the program stops with the last route that needs it"

# An administrator sends a plugin that nobody signed.
# send_own <answer>
send_own() {
  mkdir -p "$market/own"
  printf 'name: own\nversion: 1.0.0\npriority: 1\nphases: [access]\nscopes: [route]\nsoaig: ">=0.6.0"\n' > "$market/own/plugin.yaml"
  echo '{"type": "object", "additionalProperties": false}' > "$market/own/schema.json"
  cat > "$market/own/handler.lua" <<EOF
local soaig = require "soaig"
return { name = "own", version = "1.0.0", priority = 1, access = function()
  return soaig.response.exit(200, "$1")
end }
EOF
  # The wget of the image stops at the first zero byte of a file.
  # The container expands the variables.
  # shellcheck disable=SC2016
  answer=$(tar -czf - -C "$market" own | compose exec -T -e SOAIG_ADMIN_TOKEN gateway sh -c 'cat > /tmp/own.tar.gz
    { printf "POST /v1/installed-plugins?workspace=default HTTP/1.0\r\nAuthorization: Bearer %s\r\nContent-Length: %s\r\n\r\n" \
      "$SOAIG_ADMIN_TOKEN" "$(wc -c < /tmp/own.tar.gz)"; cat /tmp/own.tar.gz; sleep 1; } | nc -w 5 control-plane 8001')
  case $answer in
    *'"uploaded_by":"admin-token"'*) ;;
    *)
      echo "FAILED: the plugin is not sent: $answer" >&2
      exit 1
      ;;
  esac
}

# wait_for_own <answer>
wait_for_own() {
  attempts=30
  until compose exec -T gateway wget -qO - http://127.0.0.1:8000/own 2> /dev/null | grep -qx "$1"; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the gateway does not run the plugin that was sent: $1" >&2
      compose logs --tail 20 gateway >&2
      exit 1
    fi
    sleep 1
  done
}

send_own first
# soaigctl would refuse a plugin that is not on its machine.
admin_call PUT /v1/workspaces/default/config '{"format":"soaig/v1","services":[{"name":"own","host":"echo","port":8080}],
  "routes":[{"name":"own","service":"own","paths":["/own"]}],"plugins":[{"name":"own","plugin":"own","route":"own"}]}' > /dev/null
attempts=30
until compose logs --no-log-prefix gateway | grep -q "'own' was sent as a file and nobody signed it"; do
  attempts=$((attempts - 1))
  [ "$attempts" -gt 0 ] || { echo "FAILED: the gateway does not refuse a plugin that nobody signed" >&2; exit 1; }
  sleep 1
done
echo "ok: the gateway refuses a plugin that nobody signed"
export SOAIG_PLUGINS=bundled,installed,uploaded
start gateway control-plane
wait_for_own first
send_own second
wait_for_own second
echo "ok: a gateway that accepts such a plugin runs it, and its next file without a new version"
soaigctl apply - < examples/orders.yaml > /dev/null
admin_call DELETE /v1/installed-plugins/own '' | grep -q ' 204 ' || { echo "FAILED: the plugin stays" >&2; exit 1; }
unset SOAIG_PLUGINS SOAIG_MARKETPLACE SOAIG_MARKETPLACE_KEYS
start gateway control-plane
