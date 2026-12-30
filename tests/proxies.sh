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
docker rm --force "$named" > /dev/null
echo "ok: the gateway starts with the name of a proxy"
