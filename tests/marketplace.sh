# shellcheck shell=sh
# Installs a plugin with the control plane, from a folder that plays the marketplace, and
# checks that the gateway runs it without a restart. Sourced by "./start.sh test", after
# tests/clusters.sh, which defines admin_call.

market=deploy/dev/market
rm -rf "$market"
mkdir -p "$market"
# Gives another version to the folder of a plugin.
set_version() {
  sed -i.bak "s/^version: .*/version: $2/" "$1/plugin.yaml"
  sed -i.bak "s/version = \"[^\"]*\"/version = \"$2\"/" "$1/handler.lua"
  rm "$1"/*.bak
}
for version in 9.0.0 9.1.0; do
  cp -R plugins/mock "$market/$version"
  set_version "$market/$version" "$version"
done
# This one comes with its program, in the same version as the one of the image.
docker build --quiet --file docker/gateway.Dockerfile --target package-waf --output "$market/waf" .
# Another content for the other platform: the control plane finds a package by its hash, and
# its signature is only valid for one platform.
cp -R "$market/waf" "$market/waf-arm64"
echo "arm64" > "$market/waf-arm64/licenses.txt"
# The image does not have this one, which comes with its libraries.
docker build --quiet --file docker/gateway.Dockerfile --target package-compression --output "$market/compression" .
cp -R "$market/compression" "$market/compression-arm64"
echo "arm64" > "$market/compression-arm64/licenses.txt"
compression=$(sed -n 's/^version: //p' marketplace/plugins/compression/plugin.yaml)
waf=$(sed -n 's/^version: //p' plugins/waf/plugin.yaml)
# And this one with its database.
docker build --quiet --file docker/gateway.Dockerfile --target package-geoip --output "$market/geoip" .
set_version "$market/geoip" 9.0.0
echo 'error("this version does not start")' > "$market/9.1.0/handler.lua"
chmod -R a+rwX "$market"
# The key of the snapshots plays the one of the marketplace.
cp deploy/dev/tls/gateway-1/signing.pub deploy/dev/tls/control-plane/signing.pub
chmod a+r deploy/dev/tls/control-plane/signing.pub

pack() {
  compose run --rm --no-deps -v "$PWD/$market:/market" -v "$PWD/deploy/dev/tls/control-plane:/keys:ro" \
    --entrypoint soaigctl gateway plugin pack --key /keys/signing.key --output /market --url https://example.com --platform "${2:-any}" "/market/$1"
}
cat > "$market/marketplace.json" <<EOF
{"format": "soaig-marketplace/v1", "plugins": [{"name": "mock", "repository": "https://github.com/soaig-org/soaig-core",
  "versions": [{"version": "9.1.0", "soaig": ">=0.6.0", "packages": [$(pack 9.1.0)]},
    {"version": "9.0.0", "soaig": ">=0.6.0", "packages": [$(pack 9.0.0)]}]},
  {"name": "waf", "repository": "https://github.com/soaig-org/soaig-core", "versions": [{"version": "$waf", "soaig": ">=0.6.0",
    "packages": [$(pack waf linux/amd64), $(pack waf-arm64 linux/arm64)]}]},
  {"name": "geoip", "repository": "https://github.com/soaig-org/soaig-core", "versions": [{"version": "9.0.0", "soaig": ">=0.6.0",
    "packages": [$(pack geoip)]}]},
  {"name": "compression", "repository": "https://github.com/soaig-org/soaig-core", "versions": [{"version": "$compression",
    "soaig": ">=0.6.0", "packages": [$(pack compression linux/amd64), $(pack compression-arm64 linux/arm64)]}]}]}
EOF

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
export SOAIG_MARKETPLACE=/src/$market SOAIG_MARKETPLACE_KEYS=/etc/soaig/tls/signing.pub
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

# Waits until this engine of the WAF runs, and no other one.
wait_for_engine() {
  attempts=60
  until compose exec -T gateway ps -o args | grep '^soaig-waf' | tr '\n' ';' | grep -Eqx "soaig-waf $1;"; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the gateway does not run the engine $1" >&2
      compose exec -T gateway ps >&2
      exit 1
    fi
    sleep 1
  done
}
printf 'format: soaig/v1\nplugins: [{ name: firewall, plugin: waf }]\n' | soaigctl apply - > /dev/null
wait_for_engine '[^;]* /opt/soaig/waf-rules'
install waf "$waf"
wait_for_engine '[^;]* /var/lib/soaig/[^;]*/rules'
echo "ok: a plugin runs the program of its package, and the previous one stops"
admin_call DELETE /v1/installed-plugins/waf '' > /dev/null
wait_for_engine '[^;]* /opt/soaig/waf-rules'
echo "ok: the program of the image comes back when the package leaves"

# After a restart, the gateway reads the database at once instead of within a minute.
# loads_countries <folder>
loads_countries() {
  since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  compose restart gateway
  attempts=30
  until compose logs --no-log-prefix --since "$since" gateway | grep -q "countries loaded from $1"; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the gateway does not read the countries of $1" >&2
      exit 1
    fi
    sleep 1
  done
}
install geoip 9.0.0
attempts=30
until compose exec -T gateway wget -qO - http://127.0.0.1:8100/status 2> /dev/null | grep -q '"geoip":"9.0.0"'; do
  attempts=$((attempts - 1))
  [ "$attempts" -gt 0 ] || { echo "FAILED: the gateway does not run the installed geoip" >&2; exit 1; }
  sleep 1
done
loads_countries '/var/lib/soaig/[^,]*geoip-9.0.0/'
admin_call DELETE /v1/installed-plugins/geoip '' > /dev/null
echo "ok: the gateway reads the countries of an installed package"

install compression "$compression"
compose run --rm --use-aliases test-integration -tags=integration,installed -run '^TestCompression$'
admin_call DELETE /v1/installed-plugins/compression '' | grep -q ' 204 ' || { echo "FAILED: compression stays" >&2; exit 1; }
echo "ok: the answers are compressed with the libraries of a package"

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
