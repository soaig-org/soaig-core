# shellcheck shell=sh
# Installs a plugin that the image has too, and checks that the installed one runs, and
# that the gateway tells when it is the older of the two.
# Sourced by "./start.sh test".

folder=$(mktemp -d)
cat > "$folder/soaig.yaml" << 'YAML'
format: soaig/v1
services: [{ name: unused, host: localhost }]
routes: [{ name: hello, service: unused, paths: [/hello] }]
plugins: [{ name: answer, plugin: mock, route: hello, config: { body: installed } }]
YAML

# Runs a gateway with the version $1 of the plugin, and keeps its log in $folder/log.
run_installed() {
  rm -rf "$folder/mock"
  cp -r plugins/mock "$folder/mock"
  sed -i.bak "s/^version: .*/version: $1/" "$folder/mock/plugin.yaml"
  sed -i.bak "s/version = \"[^\"]*\"/version = \"$1\"/" "$folder/mock/handler.lua"
  chmod -R a+rX "$folder"
  gateway=$(docker run --detach -v "$folder:/etc/soaig/plugins:ro" -e SOAIG_CONFIG=/etc/soaig/plugins/soaig.yaml "${GATEWAY_IMAGE:-soaig-gateway:dev}")
  attempts=20
  until docker exec "$gateway" wget -qO - http://127.0.0.1:8100/status 2> /dev/null | grep -q "\"mock\":\"$1\""; do
    attempts=$((attempts - 1))
    if [ "$attempts" -le 0 ]; then
      echo "FAILED: the installed plugin does not replace the one of the image" >&2
      docker logs --tail 20 "$gateway" >&2
      docker rm --force "$gateway" > /dev/null
      exit 1
    fi
    sleep 0.5
  done
  docker logs "$gateway" > "$folder/log" 2>&1
  docker rm --force "$gateway" > /dev/null
}

run_installed 9.0.0
if grep -q "the installed plugin mock" "$folder/log"; then
  echo "FAILED: the gateway complains about a plugin newer than the one of the image" >&2
  exit 1
fi
run_installed 0.0.1
if ! grep -q "the installed plugin mock 0.0.1 replaces the version" "$folder/log"; then
  echo "FAILED: the gateway does not tell that the installed plugin is the older one" >&2
  exit 1
fi
rm -r "$folder"
echo "ok: an installed plugin replaces the one of the image, and an old one is reported"
