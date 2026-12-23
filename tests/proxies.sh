# shellcheck shell=sh
# Calls the gateway as a load balancer that it trusts, and checks what the service
# learns about the client. Sourced by "./start.sh test", which defines compose.

# announces <Host> <X-Forwarded-Proto> <scheme and port that the service must receive>
announces() {
  answer=$(compose exec -T gateway wget -qO - --header "Host: $1" --header "X-Forwarded-Proto: $2" --header "X-Forwarded-For: 203.0.113.9" \
    --header 'X-API-Key: demo-key-do-not-use-in-production' http://127.0.0.1:8000/orders/1)
  received=$(printf '%s' "$answer" | sed -n 's/.*"x-forwarded-port":"\([^"]*\)","x-forwarded-proto":"\([^"]*\)".*/\2 \1/p')
  if [ "$received" != "$3" ]; then
    echo "FAILED: $1 with X-Forwarded-Proto $2: got $received, want $3" >&2
    exit 1
  fi
}

announces api.test https "https 443"
announces api.test:9443 https "https 9443"
announces api.test wss "https 443"
announces api.test http "http 80"
announces api.test "https, http" "http 80"
announces api.test gopher "http 80"
echo "ok: a trusted proxy announces the scheme of the client"

# nginx refuses to start when a name is given to it as an address.
named=$(docker run --detach --add-host cafe.de:127.0.0.1 -e SOAIG_TRUSTED_PROXIES=cafe.de soaig-gateway:dev)
attempts=20
until docker exec "$named" wget -qO /dev/null http://127.0.0.1:8100/health 2> /dev/null; do
  attempts=$((attempts - 1))
  if [ "$attempts" -le 0 ]; then
    echo "FAILED: the gateway does not start with the name of a proxy" >&2
    docker logs --tail 20 "$named" >&2
    docker rm --force "$named" > /dev/null
    exit 1
  fi
  sleep 0.5
done
if docker exec "$named" pgrep -x soaig-waf > /dev/null; then
  echo "FAILED: the engine of the firewall runs without the plugin waf" >&2
  docker rm --force "$named" > /dev/null
  exit 1
fi
docker rm --force "$named" > /dev/null
echo "ok: the gateway starts with the name of a proxy, and without the engine of the firewall"

# from <address>: calls the API as a client at this address, through the load balancer.
from() {
  compose exec -T gateway wget -qO - --header "X-Forwarded-For: $1" --header 'X-Country-Code: forged' \
    --header 'X-API-Key: demo-key-do-not-use-in-production' http://127.0.0.1:8000/orders/1 2>&1 || true
}

# locates <address> <text of the answer>
locates() {
  attempts=20
  until from "$1" | grep -q "$2"; do
    attempts=$((attempts - 1))
    if [ "$attempts" -eq 0 ]; then
      echo "FAILED: a client at $1 does not get $2, but $(from "$1")" >&2
      exit 1
    fi
    sleep 0.5
  done
}

{
  cat examples/orders.yaml
  echo '  - { name: countries, plugin: geoip, route: orders, config: { deny: [US], header_name: X-Country-Code } }'
} | soaigctl apply - > /dev/null
# The network of Free, of Google, and a private one.
locates 212.27.48.10 '"x-country-code":"FR"'
locates 8.8.8.8 '403 Forbidden'
locates 10.0.0.1 '"x-country-code":"XX"'
soaigctl apply - < examples/orders.yaml > /dev/null
echo "ok: the database of the image gives the country of the client"
