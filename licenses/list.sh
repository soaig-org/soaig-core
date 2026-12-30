#!/bin/sh
# Writes THIRD_PARTY.md, the list of what Soaig is made of, with the license of each
# part. Stops when a license is not in licenses/allowed.txt. Without versions, the list
# only changes when a dependency comes, goes or changes its license.
#
#   licenses/list.sh            write the file. Needs Go, Rust, Docker, curl and jq
#   licenses/list.sh --check    say whether the file is up to date
set -eu
export LC_ALL=C
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

allowed() {
  sed 's/.* | //' "$1" | sort -u | grep -Fxv -f licenses/allowed.txt > "$work/refused" || return 0
  echo "Not in licenses/allowed.txt, see if Soaig can distribute it under Apache 2.0:" >&2
  grep -F -f "$work/refused" "$1" >&2
  exit 1
}

# Each list has lines such as "name | license".
go_modules() {
  go run github.com/google/go-licenses/v2@v2.0.1 report --ignore github.com/soaig-org "$@" 2> "$work/log" \
    > "$work/report" || { cat "$work/log" >&2; exit 1; }
  sed 's/^\([^,]*\),.*,\([^,]*\)$/\1 | \2/' "$work/report" | sort -u
}

crates() {
  for target in x86_64 aarch64; do
    (cd "$1" && cargo tree --quiet --locked --edges normal --target "$target-unknown-linux-musl" --prefix none \
      --format '{p} | {l}') || exit 1
  done > "$work/tree"
  sed -e 's/ (\*)$//' -e 's/ v[0-9][^|]*|/ |/' "$work/tree" | grep -v '^soaig-' | sort -u
}

# packages FILE: the ones of the portal, at the commit that the image holds.
packages() {
  commit=$(sed -n 's/^ADD .*soaig-portal\.git#\([0-9a-f]*\) .*/\1/p' docker/control-plane.Dockerfile)
  curl -fsSL --retry 3 "https://raw.githubusercontent.com/soaig-org/soaig-portal/$commit/package-lock.json" > "$1"
}

# alpine IMAGE: its packages.
alpine() {
  docker run --rm --entrypoint cat "$1" /lib/apk/db/installed > "$work/installed"
  awk -F: '$1 == "P" { name = $2 } $1 == "L" && $2 != "" { print name " | " $2 }' "$work/installed" | sort -u
}

table() {
  printf '\n| %s | License |\n| --- | --- |\n' "$1"
  sed 's/.*/| & |/' "$2"
}

go_modules ./cmd/soaig-control-plane ./cmd/gateway-commands > "$work/go"
(cd waf/reference && go_modules .) > "$work/go-reference"
grep -Fxv -f "$work/go" "$work/go-reference" > "$work/go-tests"
crates waf > "$work/waf"
crates mapper > "$work/mapper"
packages "$work/lock"
jq -r '.packages | to_entries[] | select(.key != "" and (.value.dev or .value.devOptional | not))
  | "\(.key | sub(".*node_modules/"; "")) | \(.value.license)"' "$work/lock" | sort -u > "$work/portal"
jq -r '[.packages | to_entries[] | select(.value.dev or .value.devOptional)
  # The builds of a tool for each system.
  | select(.value.os | not)
  | {name: .key | sub(".*node_modules/"; ""), license: .value.license}] | group_by(.license)[]
  | "\(map(.name) | unique | join(", ")) | \(.[0].license)"' "$work/lock" > "$work/portal-tools"
docker build --quiet --file docker/gateway.Dockerfile --target system --iidfile "$work/system" . > /dev/null
alpine "$(cat "$work/system")" > "$work/gateway"
alpine "$(sed -n 's/^FROM \(postgres[^ ]*\).*/\1/p' docker/demo.Dockerfile)" > "$work/demo"

for list in go waf mapper portal; do
  [ -s "$work/$list" ] || { echo "The list $list is empty" >&2; exit 1; }
  allowed "$work/$list"
done

{
  cat licenses/introduction.md
  printf '\n## Go: control plane, agent and soaigctl\n'
  table Module "$work/go"
  printf '\n## Rust: engine of the plugin waf\n'
  table Crate "$work/waf"
  printf '\n## Rust: engine of the plugin data-mapper\n'
  table Crate "$work/mapper"
  printf '\n## JavaScript and fonts: portal\n'
  table Package "$work/portal"
  printf '\n## Alpine packages: image of the gateway\n'
  table Package "$work/gateway"
  printf '\n## Alpine packages: image of the demonstration\n'
  table Package "$work/demo"
  printf '\n## Tools that Soaig does not distribute\n\nThey build and test it. Their licenses do not reach what they produce.\n'
  table "Go modules of the comparison with Coraza" "$work/go-tests"
  table "Packages that build and test the portal" "$work/portal-tools"
  cat licenses/tools.md
} > "$work/list.md"

if [ "${1:-}" = --check ]; then
  diff -u THIRD_PARTY.md "$work/list.md" || { echo "THIRD_PARTY.md is out of date: run licenses/list.sh" >&2; exit 1; }
else
  cp "$work/list.md" THIRD_PARTY.md
fi
