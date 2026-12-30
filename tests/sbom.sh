#!/bin/sh
# Fails when the SBOM of an image lacks a part of it that a scanner does not see by itself.
#
#   tests/sbom.sh GATEWAY CONTROL_PLANE    images in a registry, for one platform. Needs Docker and jq
set -eu

failed=
check() {
  image=$1
  shift
  names=$(docker buildx imagetools inspect "$image" --format '{{ json .SBOM.SPDX }}' | jq -er '.packages[].name')
  for name; do
    printf '%s\n' "$names" | grep -qFx "$name" || failed="$failed $name"
  done
}

check "$1" nginx openssl openresty pcre2 luajit ngx_lua lua-cjson lua-resty-core lua-resty-http jemalloc stdlib
check "$2" react react-dom scheduler yaml @fontsource-variable/geist github.com/jackc/pgx/v5 stdlib

if [ -n "$failed" ]; then
  echo "Missing in the SBOM:$failed" >&2
  exit 1
fi
