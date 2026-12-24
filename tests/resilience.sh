# shellcheck shell=sh
# Breaks parts of the running stack and checks that traffic goes on. Sourced by
# "./start.sh test", which defines compose.

url="http://127.0.0.1:8000/orders/1"
request() {
  compose exec -T gateway wget -qO /dev/null --header 'X-API-Key: demo-key-do-not-use-in-production' "$url"
}

check() {
  attempts=${2:-1}
  until request; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: $1" >&2
      exit 1
    fi
    sleep 1
  done
  echo "ok: $1"
}

check "the example answers"

{
  cat examples/orders.yaml
  echo '  - { name: firewall, plugin: waf, route: orders }'
} | soaigctl apply - > /dev/null
attempts=10
until compose exec -T gateway pgrep -x soaig-waf > /dev/null; do
  attempts=$((attempts - 1))
  [ "$attempts" -gt 0 ] || { echo "FAILED: the engine of the firewall does not start" >&2; exit 1; }
  sleep 1
done
echo "ok: the engine of the firewall starts with its first route"

compose stop control-plane postgres > /dev/null 2>&1
check "the gateway serves without control plane"

compose restart gateway > /dev/null 2>&1
check "a gateway restarted without control plane keeps its configuration" 10

compose exec -T gateway sh -c 'kill $(pgrep soaig-agent)'
check "the gateway serves without its agent"

compose exec -T gateway sh -c 'kill -9 $(pgrep -x soaig-waf)'
check "the gateway serves without the engine of its firewall"
attempts=10
until compose exec -T gateway pgrep -x soaig-waf > /dev/null; do
  attempts=$((attempts - 1))
  [ "$attempts" -gt 0 ] || { echo "FAILED: the engine of the firewall does not restart" >&2; exit 1; }
  sleep 1
done
echo "ok: the engine of the firewall restarts"

compose exec -T gateway sh -c 'kill -9 $(pgrep -f "nginx: worker" | head -n 1)'
check "the gateway survives a crashed worker" 3

compose up --detach --wait control-plane postgres > /dev/null 2>&1
attempts=30
until compose exec -T gateway sh -c 'pgrep soaig-agent' > /dev/null && compose logs --since 60s gateway | grep -q "connected to the control plane"; do
  attempts=$((attempts - 1))
  [ "$attempts" -gt 0 ] || { echo "FAILED: the agent does not reconnect" >&2; exit 1; }
  sleep 1
done
echo "ok: the agent reconnects"

soaigctl apply - < examples/orders.yaml > /dev/null
