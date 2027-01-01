#!/usr/bin/env bash
# Says whether one part of the engine's tests, or of the runner's, ran and passed.
#
#   tools/dogfood/engine-ran.sh dogfood-report.json <ENGINE_OUT>
#   tools/dogfood/engine-ran.sh dogfood-report.json <RUNNER_OUT> runner-tests
#
# The engine that judged the tests is the one they test. So its verdict is compared
# with what the tests themselves came to, and a green one without a run is no pass.
set -euo pipefail
report="${1:?the report af ci wrote with --report-json}" out="${2:?the directory the tests wrote to}" check="${3:-engine-tests}"
verdict="$(jq -r --arg check "$check" '[.Checks[]? | select(.Name == $check) | .Verdict] | join(",")' "$report")"
came="$(cat "$out/exit" 2> /dev/null || echo 'no result')"
echo "The report says '$verdict', and the tests ended with '$came'."
[ "$came" = 0 ] || { echo "::error::the tests of $check did not run to the end and pass"; exit 1; }
[ "$verdict" = pass ] || { echo "::error::the report does not say that $check passed"; exit 1; }
