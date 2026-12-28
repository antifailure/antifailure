#!/usr/bin/env bash
# Says whether every suite in suites/antifailure.yaml ran and passed.
#
#   tools/dogfood/suites-ran.sh dogfood-report.json
#
# `af ci` can be green without running a check, for a change it decides needs none.
set -euo pipefail
report="${1:?the report af ci wrote with --report-json}"
want="$(sed -n 's/^  - name: //p' "$(dirname "$0")/suites/antifailure.yaml" | sort)"
[ -n "$want" ] || { echo "::error::suites/antifailure.yaml names no suite"; exit 1; }
got="$(jq -r '.Checks[]? | select(.Verdict == "pass") | .Name' "$report" | sort)"
if [ "$want" != "$got" ]; then
  echo "::error::not every suite ran and passed"
  diff <(echo "$want") <(echo "$got") || true
  exit 1
fi
echo "All $(echo "$want" | wc -l | tr -d ' ') suites ran and passed."
