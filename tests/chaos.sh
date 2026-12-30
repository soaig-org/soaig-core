# shellcheck shell=sh
# Breaks two gateways and everything around them, at random, while clients check every
# answer. Sourced by "./start.sh test chaos [rounds] [seed]", which defines compose.

# shellcheck disable=SC2034 # compose reads it
override=tests/compose.chaos.yml
export SOAIG_CHAOS_ROUNDS="${1:-1}" SOAIG_CHAOS_SEED="${2:-}"

compose build --quiet gateway control-plane test-go
certificates
[ -f deploy/dev/tls/gateway-2/tls.crt ] ||
  compose run --rm --no-deps -v "$PWD/deploy/dev/tls:/out" --entrypoint soaigctl gateway certs --dir /out --data-plane gateway-2
# The routes "inspected" and "mapped" use a plugin that has a program.
# shellcheck source=tests/market.sh
. tests/market.sh
cp -R tests/plugins/inspector "$market/inspector-1.0.0"
chmod -R a+rwX "$market"
inspector=$(published inspector 1.0.0)
open_market "$inspector"
compose up --detach --wait control-plane postgres valkey
SOAIG_ADMIN_TOKEN=$(sed -n 's/^SOAIG_ADMIN_TOKEN=//p' deploy/dev/.env)
export SOAIG_ADMIN_TOKEN
# New containers: Docker remembers the ones that ran out of memory.
compose up --detach --force-recreate gateway gateway-2
compose run --rm --use-aliases --no-deps chaos
