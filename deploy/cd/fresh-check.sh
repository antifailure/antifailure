#!/usr/bin/env bash
# Should this commit be deployed, given the commit production serves now?
#
# THE QUESTION, AND HOW IT IS ANSWERED. CI for an older commit can finish after
# CI for a newer one, so a run for the older commit can start after the newer
# one is live. Deploying it would move production backwards to a build that CI
# also passed. The answer comes from git ancestry, in a checkout with the full
# history of main, and never from timestamps or from comparing strings.
#
#   fresh-check.sh decide <sha> <live> <main-head> <event> <force>
#
#     sha        the full commit this run deploys
#     live       the commit production serves, as a sha or an abbreviation of
#                one, or an empty string when no source could say
#     main-head  the current head of main, read by the caller; used only when
#                live is empty
#     event      workflow_run or workflow_dispatch
#     force      true when a manual run accepts an unknown live commit
#
# Prints one line, then exits with one of three codes:
#
#   0   proceed     deploy this commit
#   10  superseded  a newer commit is already live: deploy nothing
#   1   refuse      do not deploy, and the line says why
#
# Ordering, and what each row does, is the table in .github/workflows/cd.yml.
# deploy/cd/fresh-check_test.sh builds a throwaway repository for each row.

set -uo pipefail

is_sha() {
  # A full sha or an abbreviation of at least seven characters, in lowercase hex.
  [[ "$1" =~ ^[0-9a-f]{7,40}$ ]]
}

proceed() { echo "proceed: $1"; exit 0; }
superseded() { echo "superseded: $1"; exit 10; }
refuse() { echo "refuse: $1"; exit 1; }

decide() {
  local sha="$1" live="$2" main_head="$3" event="$4" force="$5"
  local full_sha full_live

  if ! is_sha "$sha"; then
    refuse "the commit to deploy is not a sha: '$sha'"
  fi
  full_sha="$(git rev-parse --verify -q "${sha}^{commit}")" \
    || refuse "commit $sha is not in this checkout, so its ancestry cannot be read"

  if [ -z "$live" ]; then
    # Nothing says what is live. The only commit this can deploy without
    # knowing what it replaces is the head of main, which is the newest CI
    # verdict there is. A manual run may insist with force.
    if [ -n "$main_head" ] && [ "$full_sha" = "$(git rev-parse --verify -q "${main_head}^{commit}")" ]; then
      proceed "no live commit could be read, and $sha is the head of main"
    fi
    if [ "$event" = "workflow_dispatch" ] && [ "$force" = "true" ]; then
      proceed "no live commit could be read, and this manual run set force"
    fi
    refuse "no live commit could be read, and $sha is not the head of main; a manual run may set force"
  fi

  if ! is_sha "$live"; then
    refuse "production reports '$live' as its commit, which is not a sha"
  fi
  full_live="$(git rev-parse --verify -q "${live}^{commit}")" \
    || refuse "the live commit $live is not in this checkout, so it is not on the line of main"

  # Ancestry decides. A commit is an ancestor of itself, so a redeploy of the
  # live commit proceeds through the first test.
  if git merge-base --is-ancestor "$full_live" "$full_sha"; then
    proceed "$sha is ahead of or equal to the live commit $live"
  fi
  if git merge-base --is-ancestor "$full_sha" "$full_live"; then
    superseded "live commit $live is newer than $sha, which is behind it"
  fi
  refuse "the live commit $live and $sha are not on one line of history"
}

case "${1:-}" in
  decide)
    shift
    [ "$#" -eq 5 ] || { echo "usage: fresh-check.sh decide <sha> <live> <main-head> <event> <force>" >&2; exit 2; }
    decide "$@"
    ;;
  *)
    echo "usage: fresh-check.sh decide <sha> <live> <main-head> <event> <force>" >&2
    exit 2
    ;;
esac
