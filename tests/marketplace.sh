# shellcheck shell=sh
# Installs a plugin with the control plane, from a folder that plays the marketplace, and
# checks that the gateway runs it without a restart. Sourced by "./start.sh test", after
# tests/clusters.sh, which defines admin_call.

market=deploy/dev/market
rm -rf "$market"
mkdir -p "$market"
cp -r plugins/mock "$market/mock"
sed -i.bak 's/^version: .*/version: 9.0.0/' "$market/mock/plugin.yaml"
sed -i.bak 's/version = "[^"]*"/version = "9.0.0"/' "$market/mock/handler.lua"
rm "$market"/mock/*.bak
chmod -R a+rwX "$market"
# The key of the snapshots plays the one of the marketplace.
cp deploy/dev/tls/gateway-1/signing.pub deploy/dev/tls/control-plane/signing.pub
chmod a+r deploy/dev/tls/control-plane/signing.pub

package=$(compose run --rm --no-deps -v "$PWD/$market:/market" -v "$PWD/deploy/dev/tls/control-plane:/keys:ro" \
  --entrypoint soaigctl gateway plugin pack --key /keys/signing.key --output /market --url https://example.com /market/mock)
cat > "$market/marketplace.json" <<EOF
{"format": "soaig-marketplace/v1", "plugins": [{"name": "mock", "repository": "https://github.com/soaig-org/soaig-core",
  "versions": [{"version": "9.0.0", "soaig": ">=0.6.0", "packages": [$package]}]}]}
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
answer=$(admin_call PUT /v1/installed-plugins/mock '{}')
case $answer in
  *" 200 OK"*) ;;
  *)
    echo "FAILED: the plugin is not installed: $answer" >&2
    exit 1
    ;;
esac
wait_for_mock 9.0.0
echo "ok: the gateway runs a plugin that the control plane installed"

compose pause control-plane
compose restart gateway
wait_for_mock 9.0.0
compose unpause control-plane
echo "ok: the plugin stays after a restart without the control plane"

admin_call DELETE /v1/installed-plugins/mock '' > /dev/null
wait_for_mock "$bundled"
echo "ok: the plugin of the image comes back"
unset SOAIG_MARKETPLACE SOAIG_MARKETPLACE_KEYS
start gateway control-plane
