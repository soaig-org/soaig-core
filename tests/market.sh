# shellcheck shell=sh
# Makes a folder that plays the marketplace, for tests/marketplace.sh and tests/chaos.sh.

market=deploy/dev/market
rm -rf "$market"
mkdir -p "$market"

# set_version FOLDER VERSION: gives another version to the folder of a plugin.
set_version() {
  sed -i.bak "s/^version: .*/version: $2/" "$1/plugin.yaml"
  sed -i.bak "s/version = \"[^\"]*\"/version = \"$2\"/" "$1/handler.lua"
  rm "$1"/*.bak
}

# published NAME VERSION...: the entry of a plugin in the catalog. Each version is a folder
# of the market, NAME-VERSION. The key of the snapshots plays the one of the marketplace.
published() {
  printf '{"name": "%s", "repository": "https://github.com/soaig-org/soaig-marketplace", "versions": [' "$1"
  name=$1 separator=
  shift
  for version in "$@"; do
    package=$(compose run --rm --no-deps -v "$PWD/$market:/market" -v "$PWD/deploy/dev/tls/control-plane:/keys:ro" \
      --entrypoint soaigctl gateway plugin pack --key /keys/signing.key --output /market --url https://example.com "/market/$name-$version")
    printf '%s{"version": "%s", "soaig": ">=0.6.0", "packages": [%s]}' "$separator" "$version" "$package"
    separator=,
  done
  printf ']}'
}

# open_market ENTRY...: writes the catalog. The next start of the stack reads it.
open_market() {
  (IFS=,; printf '{"format": "soaig-marketplace/v1", "plugins": [%s]}' "$*") > "$market/marketplace.json"
  cp deploy/dev/tls/gateway-1/signing.pub deploy/dev/tls/control-plane/signing.pub
  chmod a+r deploy/dev/tls/control-plane/signing.pub
  export SOAIG_MARKETPLACE=/src/$market SOAIG_MARKETPLACE_KEYS=/etc/soaig/tls/signing.pub
}
