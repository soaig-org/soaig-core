# shellcheck shell=sh
# Sourced by start.sh, with the name of an image of the gateway. docker/gateway.Dockerfile
# removes files of OpenResty: finds the library or the Lua module that something else
# still needs, even when it is only loaded in rare cases.
say "Files of $1"

# Each program and library finds the libraries that it is linked to.
docker run --rm --user 0 --entrypoint sh "$1" -c '
  find / -xdev -type f \( -name "*.so" -o -name "*.so.*" -o -perm -u+x \) -exec sh -c "
    for file; do ldd \"\$file\" 2>&1 | grep \"Error loading\" | sed \"s|^|\$file: |\"; done" sh {} + > /tmp/missing
  cat /tmp/missing
  [ ! -s /tmp/missing ]' || die "A library is missing in the image of the gateway."

# nginx loads every Lua module of OpenResty, with the libraries that they open.
docker run --rm --volume "$PWD/tests/image.conf:/image.conf:ro" --entrypoint openresty "$1" -e /dev/stderr -p /tmp -c /image.conf ||
  die "A Lua module does not load in the image of the gateway."

# musl says nothing when it does not find the library of LD_PRELOAD: nginx would only be slower.
image_gateway=$(docker run --detach "$1")
attempts=40
until docker exec "$image_gateway" grep -q libjemalloc /proc/1/maps; do
  attempts=$((attempts - 1))
  if [ "$attempts" -le 0 ]; then
    docker logs --tail 20 "$image_gateway" >&2
    docker rm --force "$image_gateway" > /dev/null
    die "nginx does not use jemalloc in the image of the gateway."
  fi
  sleep 0.25
done
docker rm --force "$image_gateway" > /dev/null
