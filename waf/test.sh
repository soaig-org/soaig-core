#!/bin/sh
# Linter and tests of the engine, with the minimum coverage. They need the rules and the
# answers of Coraza:
#
#   waf/rules.sh waf/crs
#   go -C waf/reference run . > waf/reference.jsonl
set -eu
cd "$(dirname "$0")"
minimum=97

cargo fmt --check
cargo clippy --locked --release --all-targets -- -D warnings
# The entry point is covered by the integration tests.
cargo llvm-cov --locked --release --ignore-filename-regex 'main\.rs' --fail-under-lines "$minimum"
