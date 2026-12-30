# shellcheck shell=sh
# Stops the gateway right after calls that have a price, and checks that each one is
# in the costs of the month. Then checks that a budget stops the calls. Sourced by "./start.sh test", which defines compose.

priced_calls() {
  # The container expands the variable.
  # shellcheck disable=SC2016
  compose exec -T -e SOAIG_ADMIN_TOKEN gateway sh -c \
    'wget -qO - --header "Authorization: Bearer $SOAIG_ADMIN_TOKEN" "http://control-plane:8001/v1/costs?workspace=default"' |
    grep -o '"calls":[0-9]*' | awk -F : '{ total += $2 } END { print total + 0 }'
}

# order <number of calls>
order() {
  compose exec -T gateway sh -c "for i in \$(seq $1); do
    wget -qO /dev/null --header 'X-API-Key: demo-key-do-not-use-in-production' http://127.0.0.1:8000/orders/1 || exit 1
  done"
}

# costs <calls that must be there> <what is checked>
costs() {
  attempts=30
  until counted=$(priced_calls) && [ "$counted" -eq "$1" ]; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: $2: $counted calls instead of $1" >&2
      exit 1
    fi
    sleep 1
  done
  echo "ok: $2"
}

{
  cat examples/orders.yaml
  echo '  - { name: price, plugin: pricing, route: orders, config: { price: 0.002 } }'
} | soaigctl apply - > /dev/null
before=$(priced_calls)
# The first call that counts tells that the gateway has the price.
attempts=30
until order 1 && sleep 1 && [ "$(priced_calls)" -gt "$before" ]; do
  attempts=$((attempts - 1))
  [ "$attempts" -gt 0 ] || { echo "FAILED: no call is counted" >&2; exit 1; }
done
sleep 11 # the last of these calls is reported
before=$(priced_calls)

order 20
compose restart gateway > /dev/null 2>&1
ready gateway
costs $((before + 20)) "a gateway that stops reports its last calls"

compose stop control-plane > /dev/null 2>&1
order 10
compose restart gateway > /dev/null 2>&1
ready gateway
order 5
compose up --detach --wait control-plane > /dev/null 2>&1
costs $((before + 35)) "the calls made without control plane are counted later"

# The gateway may wait several seconds before it calls again a control plane that stopped.
follows() {
  # The container expands the variable.
  # shellcheck disable=SC2016
  states=$(compose exec -T -e SOAIG_ADMIN_TOKEN gateway sh -c \
    'wget -qO - --header "Authorization: Bearer $SOAIG_ADMIN_TOKEN" http://control-plane:8001/v1/data-planes' | grep -o '"state":"[a-z]*"')
  echo "$states" | grep -q healthy && ! echo "$states" | grep -q outdated
}

# budget <calls that it pays for>. Every call so far had the same price.
budget() {
  {
    cat examples/orders.yaml
    echo "  - { name: price, plugin: pricing, route: orders, config: { price: 0.002, over_budget: block, budget: $(awk "BEGIN { print $1 * 0.002 }") } }"
  } | soaigctl apply - > /dev/null
  attempts=30
  until follows; do
    attempts=$((attempts - 1))
    [ "$attempts" -gt 0 ] || { echo "FAILED: the gateway does not follow the configuration" >&2; exit 1; }
    sleep 1
  done
  sleep 3 # it learns what is already spent
}

# This gateway restarted: only the control plane knows what the calls before cost.
spent=$(priced_calls)
budget $((spent + 5))
order 5 || { echo "FAILED: calls are refused before the end of the budget" >&2; exit 1; }
if order 1 2> /dev/null; then
  echo "FAILED: a call passes once the budget is spent" >&2
  exit 1
fi
echo "ok: the gateway refuses the calls once the budget is spent"
budget $((spent + 100))
order 1 || { echo "FAILED: calls are refused after the budget was raised" >&2; exit 1; }
echo "ok: a higher budget lets the calls pass again"

soaigctl apply - < examples/orders.yaml > /dev/null
