#!/bin/sh
# Fails when an image is larger than its limit, in MB to download for one platform.
# To raise a limit, change it in the pull request that needs it, and say why there.
#
#   tests/image-size.sh GATEWAY CONTROL_PLANE DEMO    images in a registry. Needs Docker and jq
set -eu

# The attestations stand beside the image, with an unknown platform.
size_of() {
  digest=$(docker buildx imagetools inspect --raw "$1" |
    jq -er '[.manifests[] | select(.platform.architecture != "unknown")][0].digest')
  docker buildx imagetools inspect --raw "${1%:*}@$digest" | jq -er '[.layers[].size] | add'
}

failed=
check() {
  size=$(size_of "$2")
  echo "$1: $(echo "$size" | awk '{ printf "%.1f", $1 / 1000000 }') MB, $3 MB at most"
  [ "$size" -le "$(($3 * 1000000))" ] || failed="$failed $1"
}

check gateway "$1" 27
check control-plane "$2" 12
check demo "$3" 155

if [ -n "$failed" ]; then
  echo "Too large:$failed. Make it lighter, or raise its limit in $0 and say why." >&2
  exit 1
fi
