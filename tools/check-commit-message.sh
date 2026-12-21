#!/bin/sh
# The first line of a commit message follows Conventional Commits, in 72 characters at most.
#
# Usage: tools/check-commit-message.sh <message file>
set -eu

subject=$(head -n 1 "$1")
types="feat|fix|docs|test|refactor|perf|build|ci|chore"

case $subject in
    "Merge "* | "Revert "* | "fixup! "* | "squash! "*) exit 0 ;;
esac

if ! printf '%s\n' "$subject" | grep -qE "^($types)(\([a-z0-9./-]+\))?!?: [^ ]"; then
    echo "Expected \"type: subject\", with one of these types: $types" >&2
    exit 1
fi
if [ "${#subject}" -gt 72 ]; then
    echo "The first line has ${#subject} characters, 72 at most" >&2
    exit 1
fi
