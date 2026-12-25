#!/bin/sh
# Unit tests of the Go code, with the minimum coverage. Arguments go to go test.
set -eu
minimum=97
profile=$(mktemp)

# The list of packages must be split into words.
# shellcheck disable=SC2046
go test -coverprofile="$profile" -coverpkg=./... "$@" $(go list ./... | grep -v -e /cmd/ -e /syncpb -e /waf/reference)

# Generated code, test helpers and entry points (covered by the integration
# tests) do not count.
grep -v -e /cmd/ -e /syncpb/ -e /testcert/ -e /testdb/ -e /testkube/ -e /waf/reference/ "$profile" > "$profile.filtered"
go tool cover -func "$profile.filtered" | awk -v minimum=$minimum '
  /^total:/ { sub("%", "", $NF); total = $NF }
  END { print "coverage: " total "%"; if (total + 0 < minimum) { print "below " minimum "%"; exit 1 } }'
rm -f "$profile" "$profile.filtered"
