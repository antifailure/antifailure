#!/usr/bin/env bash
# Production goes back when main turns out to be broken.
#
# cd.yml deploys a push without waiting for CI, so a commit can be live for the
# ten minutes CI needs to find something wrong with it. This is what happens
# next: cd-rollback.yml runs when CI finishes on main and calls the two halves
# of this file.
#
#   rollback.sh decide <ci-run-id> <sha>
#     Prints go=true or go=false. It is true only when a job that judges the
#     control plane FAILED and the commit is still the head of main. Cancelled
#     and skipped are not failures. A newer commit is already being deployed and
#     judged on its own, so an older red is left to it.
#
#   rollback.sh run <resource-group> <app> <red-sha> <base-url>
#     Moves traffic to the revision that served before the red one, checks the
#     public address, and exits non-zero because main is still broken.
#
# WHAT IT DOES NOT DO. It does not undo a migration, so an older build has to
# tolerate the newer schema, as it already does during every deploy. It
# deactivates nothing, so the red revision is there to read. It never moves to a
# revision whose own commit CI failed.
#
# ONCE MAIN IS FIXED nothing has to be undone: the fix is a push, and that push
# deploys. If the red was the check rather than the code, run the cd workflow by
# hand with the commit.

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="${REPO:?owner/name of the repository}"

# The jobs that judge what production runs. The engine, the site and the runner
# are published separately, so a red there says nothing about the hosted app.
JUDGES='["control plane","enterprise"]'

say() { printf '\n=== %s\n' "$*"; }

live_commit() {
  curl -sS -m 10 "$1/readyz" 2>/dev/null \
    | sed -n 's/.*"commit"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' || true
}

decide() {
  local run="$1" sha="$2" failed head
  failed="$(gh api --paginate "repos/$REPO/actions/runs/$run/jobs?per_page=100" \
    --jq ".jobs[] | select(.conclusion == \"failure\") | .name | select(. as \$n | $JUDGES | index(\$n))")"
  if [ -z "$failed" ]; then
    echo "nothing that judges the control plane failed in run $run" >&2
    echo "go=false"
    return 0
  fi
  head="$(gh api "repos/$REPO/commits/main" --jq .sha)"
  if [ "$head" != "$sha" ]; then
    echo "main has moved on to $head, which is deployed and judged on its own" >&2
    echo "go=false"
    return 0
  fi
  echo "failed on $sha: $(printf '%s' "$failed" | tr '\n' ' ')" >&2
  echo "go=true"
}

run() {
  local rg="$1" app="$2" red="$3" base="$4"
  local live serving born target short commit verdicts attempt moved

  live="$(live_commit "$base")"
  if [ -z "$live" ]; then
    echo "::error title=Rollback could not start::$base/readyz named no commit, so what is live is unknown. $red failed CI. Nothing was moved."
    return 1
  fi
  if [ "$live" != "$red" ]; then
    say "nothing to roll back: $base serves $live, not $red"
    return 0
  fi

  serving="$(az containerapp ingress traffic show -n "$app" -g "$rg" \
    --query "[?weight>\`0\`] | [0].revisionName" -o tsv)"
  born="$(az containerapp revision show -n "$app" -g "$rg" --revision "$serving" \
    --query "properties.createdTime" -o tsv)"
  if [ -z "$serving" ] || [ -z "$born" ]; then
    echo "::error title=Rollback could not start::the revision serving $red could not be read. Nothing was moved."
    return 1
  fi

  # The newest active revision that is older than the one serving and carries
  # the name deploy.sh gives. One made by a Terraform apply was never deployed.
  target="$(az containerapp revision list -n "$app" -g "$rg" \
      --query "[?properties.active].[properties.createdTime, name]" -o tsv \
    | awk -v born="$born" -v name="^${app}--c[0-9a-f]+-[0-9]+\$" '$1 < born && $2 ~ name' \
    | sort | tail -1 | cut -f2)"
  if [ -z "$target" ]; then
    echo "::error title=No revision to roll back to::$app serves $red, which failed CI, and no earlier deployed revision is active. Nothing was moved."
    return 1
  fi

  short="${target##*--c}"; short="${short%-*}"
  commit="$(git rev-parse --verify -q "${short}^{commit}")" || {
    echo "::error title=Rollback refused::$target names $short, which is not in this checkout. Nothing was moved."
    return 1
  }
  if ! verdicts="$(gh api "repos/$REPO/actions/workflows/ci.yml/runs?branch=main&event=push&head_sha=$commit" \
      --jq '.workflow_runs[].conclusion')"; then
    echo "::error title=Rollback refused::CI's verdict on $commit could not be read. Nothing was moved."
    return 1
  fi
  # A run superseded by a newer push is cancelled, which is no verdict rather
  # than a bad one, and that build has served. A failed one is a bad verdict.
  if grep -qx failure <<<"$verdicts" && ! grep -qx success <<<"$verdicts"; then
    echo "::error title=Rollback refused::the revision before it is $commit, which failed CI as well. $app still serves $red."
    return 1
  fi

  say "$red failed CI. Moving traffic from $serving to $target"
  moved=false
  for attempt in 1 2 3 4 5; do
    if az containerapp ingress traffic set -n "$app" -g "$rg" --revision-weight "$target=100" -o none; then
      moved=true
      break
    fi
    echo "attempt $attempt of 5 did not move traffic"
    sleep $((attempt * 3))
  done
  if [ "$moved" != true ]; then
    echo "::error title=Rollback did not move traffic::$app still serves $red, which failed CI. Shift it onto $target by hand."
    return 1
  fi
  if ! "$HERE/health-gate.sh" "$base" "$commit" 60 2; then
    echo "::error title=Rollback is not healthy::traffic was moved to $target and $base does not answer ready on $commit. This needs a person now."
    return 1
  fi
  echo "::error title=Production was rolled back::$red failed CI on main, so $base serves $commit again. Migrations were not undone. Push a fix, which deploys itself."
  return 1
}

case "${1:-}" in
  decide) shift; [ "$#" -eq 2 ] || { echo "usage: rollback.sh decide <ci-run-id> <sha>" >&2; exit 2; }; decide "$@" ;;
  run) shift; [ "$#" -eq 4 ] || { echo "usage: rollback.sh run <rg> <app> <red-sha> <base-url>" >&2; exit 2; }; run "$@" ;;
  *) echo "usage: rollback.sh decide|run ..." >&2; exit 2 ;;
esac
