# shellcheck shell=sh
# Checks that the address of the client that a plugin gives reaches the access log and the
# service. The gateway is its own service here: the second route takes the address from
# the X-Real-IP that the first one sent. Sourced by "./start.sh test".

folder=$(mktemp -d)
cp -R tests/plugins/visitor "$folder/visitor"
cat > "$folder/soaig.yaml" << 'YAML'
format: soaig/v1
services: [{ name: itself, host: 127.0.0.1, port: 8000, path: /second }]
routes:
  - { name: first, service: itself, paths: [/first] }
  - { name: second, service: itself, paths: [/second] }
plugins:
  - { name: first, plugin: visitor, route: first, config: { header_name: X-Visitor } }
  - { name: second, plugin: visitor, route: second, config: { header_name: X-Real-IP } }
  - { name: answer, plugin: mock, route: second }
YAML
chmod -R a+rX "$folder"
gateway=$(docker run --detach -v "$folder:/etc/soaig/plugins:ro" -e SOAIG_CONFIG=/etc/soaig/plugins/soaig.yaml \
  -e SOAIG_PLUGINS=bundled,visitor "${GATEWAY_IMAGE:-soaig-gateway:dev}")
attempts=20
until docker exec "$gateway" wget -qO /dev/null --header 'X-Visitor: 2001:db8::7' http://127.0.0.1:8000/first 2> /dev/null; do
  attempts=$((attempts - 1))
  [ "$attempts" -gt 0 ] || break
  sleep 0.5
done
# The gateway writes its access log every second, and when it stops.
docker stop "$gateway" > /dev/null
docker logs "$gateway" > "$folder/log" 2>&1
docker rm --force "$gateway" > /dev/null
seen=$(grep '"status":200' "$folder/log" | grep -c '"client":"2001:db8::7"' || true)
if [ "$seen" != 2 ]; then
  echo "FAILED: the address that a plugin gives does not reach the log and the service" >&2
  tail -20 "$folder/log" >&2
  exit 1
fi
rm -r "$folder"
echo "ok: the address that a plugin gives reaches the log and the service"
