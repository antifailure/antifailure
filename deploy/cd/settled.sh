#!/usr/bin/env bash
# Can the live commit stand for everything that was last applied?
#
# changed-since.sh compares against the live commit, and that is only right when
# the live commit is also the last one whose configuration reached the app. It
# is not after a deploy that applied its settings and then failed, or after a
# rollback: the older commit is live while the app's template still carries the
# newer one's settings, and a push that reverts them would show no difference
# from what is live and skip the very step that takes them out.
#
# Prints the live commit when both of these hold, and nothing otherwise, which
# changed-since.sh reads as "skip nothing":
#
#   the app's newest revision is the live commit's, so nothing newer was applied
#   the last cd run on main that finished ended in success
#
#   settled.sh <live-sha> <resource-group> <app> <this-run-id>

set -uo pipefail

live="${1:-}"; rg="${2:?resource group}"; app="${3:?container app}"; self="${4:?this run id}"
repo="${REPO:?owner/name of the repository}"

[ -n "$live" ] || exit 0

newest="$(az containerapp show -n "$app" -g "$rg" --query properties.latestRevisionName -o tsv 2>/dev/null)"
case "$newest" in
  "${app}--c${live:0:8}-"*) ;;
  *) echo "settled: the newest revision is '${newest:-unreadable}', not one of $live" >&2; exit 0 ;;
esac

# A run replaced while it waited is cancelled and applied nothing, but one
# cancelled half way did, and the two look the same, so neither counts.
last="$(gh api "repos/$repo/actions/workflows/cd.yml/runs?branch=main&status=completed&per_page=5" \
  --jq "[.workflow_runs[] | select(.id != $self)][0].conclusion" 2>/dev/null)"
if [ "$last" != success ]; then
  echo "settled: the deploy before this one ended as '${last:-unreadable}'" >&2
  exit 0
fi
printf '%s\n' "$live"
