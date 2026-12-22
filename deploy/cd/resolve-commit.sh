#!/usr/bin/env bash
# Which commit does this run deploy? Prints the full sha and checks it out.
#
# A push names its own commit. A manual run may name a short sha or nothing,
# which means the head of main. Anything that is not on main is refused here,
# before an image is built from it.
#
#   resolve-commit.sh <requested-or-empty>
#
# REPO is owner/name. The checkout may be shallow.

set -euo pipefail

requested="${1:-main}"
repo="${REPO:?owner/name of the repository}"

sha="$(gh api "repos/$repo/commits/$requested" --jq .sha)"
if ! [[ "$sha" =~ ^[0-9a-f]{40}$ ]]; then
  echo "::error::GitHub did not return a full commit sha for '$requested'." >&2
  exit 1
fi

# Behind means it is an ancestor of main, identical means it is main's head.
status="$(gh api "repos/$repo/compare/main...$sha" --jq .status)"
case "$status" in
  behind|identical) echo "$sha is $status against main, so it is on main." >&2 ;;
  *) echo "::error::$sha is '$status' against main. Only commits on main deploy." >&2; exit 1 ;;
esac

if [ "$(git rev-parse HEAD)" != "$sha" ]; then
  git fetch -q --depth 1 origin "$sha" >&2
  git checkout -q --detach "$sha" >&2
fi
echo "$sha"
