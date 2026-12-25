#!/bin/sh
# A branch is named after its type, from Conventional Commits, and its issue: feat/123-short-description.
#
# Usage: tools/check-branch-name.sh <branch> [owner/repository]
# With a repository, checks on GitHub that the issue exists. Needs gh.
set -eu

branch=$1
repository=${2:-}
types="feat|fix|docs|test|refactor|perf|build|ci|chore"

# No name: no branch is checked out
case $branch in
    "" | main | dependabot/*) exit 0 ;;
esac

if ! printf '%s\n' "$branch" | grep -qE "^($types)/[1-9][0-9]*(-[a-z0-9]+)+$"; then
    echo "The branch \"$branch\" is not named \"type/issue-description\", with one of these types: $types" >&2
    exit 1
fi
[ -n "$repository" ] || exit 0

issue=${branch#*/}
issue=${issue%%-*}
# GitHub gives the pull requests among the issues
if ! is_issue=$(gh api "repos/$repository/issues/$issue" --jq '.pull_request == null'); then
    echo "Cannot read the issue #$issue of $repository" >&2
    exit 1
fi
if [ "$is_issue" != true ]; then
    echo "#$issue of $repository is a pull request, not an issue" >&2
    exit 1
fi
