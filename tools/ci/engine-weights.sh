#!/usr/bin/env bash
# Measures how long each engine package takes, and writes it down for the division of
# the engine tests into parts (tools/internal/shard/weights.json).
#
#   tools/ci/engine-weights.sh [how many green CI runs on main to read, 4 unless said]
#
# The longest time of each package counts, because a part has to fit on a slow day.
# Give it run numbers to read exactly those: tools/ci/engine-weights.sh 52557074936 ...
set -euo pipefail
cd "$(dirname "$0")/../.."
if [ "${1:-4}" -lt 100 ]; then
  read -ra runs <<< "$(gh run list --workflow ci.yml --branch main --status success --limit "${1:-4}" --json databaseId --jq '[.[].databaseId] | join(" ")')"
else
  runs=("$@")
fi
[ "${#runs[@]}" -gt 0 ] || { echo "there is no green CI run on main to read" >&2; exit 1; }
log="$(mktemp)"
trap 'rm -f "$log"' EXIT
for run in "${runs[@]}"; do
  jobs="$(gh api --paginate "repos/{owner}/{repo}/actions/runs/$run/jobs?per_page=100" --jq '.jobs[] | select(.conclusion == "success" and (.name | test("^engine tests [0-9]"))) | .id')"
  # A run that changed only the website has none. Half of the parts would be half of the packages.
  [ "$(wc -w <<< "$jobs")" -ge 2 ] || { echo "run $run has no engine tests, so it is left out" >&2; continue; }
  for job in $jobs; do gh api "repos/{owner}/{repo}/actions/jobs/$job/logs" >> "$log"; done
done
awk '
  { sub(/^[^ ]+Z /, "") }
  $1 == "ok" && $3 ~ /^[0-9.]+s$/ { t = int($3 + 0.999); if (t > w[$2]) w[$2] = t }
  $1 == "?" && !($2 in w) { w[$2] = 1 }
  END { for (p in w) print p, (w[p] < 1 ? 1 : w[p]) }
' "$log" | sort | jq -Rn '[inputs | split(" ") | {(.[0]): (.[1] | tonumber)}] | add // {}' > "$log.json"
[ "$(jq length "$log.json")" -gt 90 ] || { echo "only $(jq length "$log.json") packages were found, so nothing is written" >&2; rm -f "$log.json"; exit 1; }
mv "$log.json" tools/internal/shard/weights.json
echo "wrote $(jq length tools/internal/shard/weights.json) packages from ${#runs[@]} runs"
