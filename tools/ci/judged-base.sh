#!/usr/bin/env bash
# judged-base.sh - Find the newest main commit whose CI push run concluded success.
#
# On main a newer push replaces the run of an older head that still waits, so a
# push run's github.event.before can be a commit that was never judged. Range-
# based checks must instead cover everything since the newest main commit whose
# CI push run concluded success.
#
# Usage: judged-base.sh <repo owner/name> [head-ref, default HEAD]
#
# Runs: gh api "repos/$repo/actions/workflows/ci.yml/runs?branch=main&event=push&status=success&per_page=100"
# --jq '.workflow_runs[].head_sha' (newest first), and prints the first sha that:
#   (1) exists as a commit in the checkout
#   (2) is NOT equal to the head commit
#   (3) is a strict ancestor of the head (git merge-base --is-ancestor)
# Exit 0 and print only that sha.
# Fail closed with exit 1 and a one-line "judged-base: ..." message on stderr when
# the API call fails, returns nothing, or no returned sha qualifies (covers a
# force push to unrelated history). Never fall back to a guess.

set -uo pipefail

usage() {
  echo "usage: judged-base.sh <repo owner/name> [head-ref]" >&2
  exit 2
}

[ "$#" -ge 1 ] && [ "$#" -le 2 ] || usage

repo="$1"
head_ref="${2:-HEAD}"

# Resolve head_ref to a full sha
head_sha="$(git rev-parse --verify -q "${head_ref}^{commit}")" \
  || { echo "judged-base: head ref '$head_ref' not found in checkout" >&2; exit 1; }

# Fetch successful CI runs from GitHub API
api_url="repos/${repo}/actions/workflows/ci.yml/runs?branch=main&event=push&status=success&per_page=100"
shas_json="$(gh api "$api_url" --jq '.workflow_runs[].head_sha' 2>&1)" \
  || { echo "judged-base: gh api call failed: $shas_json" >&2; exit 1; }

# If empty output, no successful runs
[ -n "$shas_json" ] || { echo "judged-base: no successful CI runs found" >&2; exit 1; }

# Process each sha (newest first)
while IFS= read -r sha; do
  [ -n "$sha" ] || continue

  # Skip if sha equals head commit
  [ "$sha" = "$head_sha" ] && continue

  # Check if sha exists in checkout
  git rev-parse --verify -q "${sha}^{commit}" >/dev/null 2>&1 || continue

  # Check if sha is a strict ancestor of head
  git merge-base --is-ancestor "$sha" "$head_sha" || continue

  # Found it
  echo "$sha"
  exit 0
done <<< "$shas_json"

# No qualifying sha found
echo "judged-base: no successful CI run qualifies as judged base for $head_sha" >&2
exit 1