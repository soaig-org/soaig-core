# shellcheck shell=sh
# Installs a plugin that the image has too, and checks that the installed one runs.
# Sourced by "./start.sh test".

folder=$(mktemp -d)
cp -r plugins/mock "$folder/mock"
sed -i.bak 's/^version: .*/version: 9.0.0/' "$folder/mock/plugin.yaml"
sed -i.bak 's/version = "[^"]*"/version = "9.0.0"/' "$folder/mock/handler.lua"
cat > "$folder/soaig.yaml" << 'YAML'
format: soaig/v1
services: [{ name: unused, host: localhost }]
routes: [{ name: hello, service: unused, paths: [/hello] }]
plugins: [{ name: answer, plugin: mock, route: hello, config: { body: installed } }]
YAML
chmod -R a+rX "$folder"

gateway=$(docker run --detach -v "$folder:/etc/soaig/plugins:ro" -e SOAIG_CONFIG=/etc/soaig/plugins/soaig.yaml "${GATEWAY_IMAGE:-soaig-gateway:dev}")
attempts=20
until docker exec "$gateway" wget -qO - http://127.0.0.1:8100/status 2> /dev/null | grep -q '"mock":"9.0.0"'; do
  attempts=$((attempts - 1))
  if [ "$attempts" -le 0 ]; then
    echo "FAILED: the installed plugin does not replace the one of the image" >&2
    docker logs --tail 20 "$gateway" >&2
    docker rm --force "$gateway" > /dev/null
    exit 1
  fi
  sleep 0.5
done
docker rm --force "$gateway" > /dev/null
rm -r "$folder"
echo "ok: an installed plugin replaces the one of the image"
