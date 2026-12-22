#!/bin/sh
# Development only: soaig-watch DIR COMMAND...
# Runs a command, and restarts it when a source file of DIR changes.
set -eu
dir=$1
shift

fingerprint() {
  # deploy/dev holds the state of the running stack.
  find "$dir" -path '*/deploy/dev' -prune -o -type f \( -name '*.go' -o -name '*.lua' -o -name '*.html' -o -name '*.json' -o -name '*.yaml' -o -name '*.sql' \) \
    -exec stat -c '%n %Y %s' {} + 2>/dev/null | sort | md5sum
}

stop() {
  kill "$child" 2>/dev/null || true
  wait "$child" 2>/dev/null || true
}
trap 'stop; exit 0' INT TERM QUIT

while true; do
  before=$(fingerprint)
  "$@" &
  child=$!
  while [ "$(fingerprint)" = "$before" ]; do
    sleep 1 &
    wait $! || true
  done
  echo "soaig-watch: files changed, restarting" >&2
  stop
done
