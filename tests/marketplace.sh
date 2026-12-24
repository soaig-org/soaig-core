# shellcheck shell=sh
# Installs a plugin with the control plane, from a folder that plays the marketplace, and
# checks that the gateway runs it without a restart. Sourced by "./start.sh test", after
# tests/clusters.sh, which defines admin_call.

market=deploy/dev/market
rm -rf "$market"
mkdir -p "$market"
# Copies the plugin "mock" with another version.
write_mock() {
  cp -r plugins/mock "$market/$1"
  sed -i.bak "s/^version: .*/version: $1/" "$market/$1/plugin.yaml"
  sed -i.bak "s/version = \"[^\"]*\"/version = \"$1\"/" "$market/$1/handler.lua"
  rm "$market/$1"/*.bak
}
write_mock 9.0.0
write_mock 9.1.0
echo 'error("this version does not start")' > "$market/9.1.0/handler.lua"
chmod -R a+rwX "$market"
# The key of the snapshots plays the one of the marketplace.
cp deploy/dev/tls/gateway-1/signing.pub deploy/dev/tls/control-plane/signing.pub
chmod a+r deploy/dev/tls/control-plane/signing.pub

pack() {
  compose run --rm --no-deps -v "$PWD/$market:/market" -v "$PWD/deploy/dev/tls/control-plane:/keys:ro" \
    --entrypoint soaigctl gateway plugin pack --key /keys/signing.key --output /market --url https://example.com "/market/$1"
}
cat > "$market/marketplace.json" <<EOF
{"format": "soaig-marketplace/v1", "plugins": [{"name": "mock", "repository": "https://github.com/soaig-org/soaig-core",
  "versions": [{"version": "9.1.0", "soaig": ">=0.6.0", "packages": [$(pack 9.1.0)]},
    {"version": "9.0.0", "soaig": ">=0.6.0", "packages": [$(pack 9.0.0)]}]}]}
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
install_mock() {
  answer=$(admin_call PUT /v1/installed-plugins/mock "{\"version\":\"$1\"}")
  case $answer in
    *" 200 OK"*) ;;
    *)
      echo "FAILED: the plugin is not installed: $answer" >&2
      exit 1
      ;;
  esac
}

install_mock 9.0.0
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
install_mock 9.1.0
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
unset SOAIG_MARKETPLACE SOAIG_MARKETPLACE_KEYS
start gateway control-plane
