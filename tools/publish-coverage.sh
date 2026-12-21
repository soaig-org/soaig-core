#!/bin/sh
# Writes a measured coverage in the "badges" branch, where the badge of the
# README reads it. Usage: publish-coverage.sh NAME PERCENT
set -eu
name=$1
percent=$2

case $percent in
  '' | *[!0-9.]*) echo "\"$percent\" is not a percentage" >&2; exit 1 ;;
esac

file="repos/$GITHUB_REPOSITORY/contents/$name.json"
content=$(printf '{"schemaVersion":1,"label":"%s coverage","message":"%s%%","color":"brightgreen"}\n' "$name" "$percent" | base64 -w 0)
previous=$(gh api "$file?ref=badges" --jq .sha 2> /dev/null) || previous=

gh api -X PUT "$file" -f branch=badges -f message="chore: coverage of $name is $percent%" \
  -f content="$content" ${previous:+-f sha="$previous"} --silent
