#!/usr/bin/env bash
# Says whether one part of the engine's tests ran and passed.
#
#   tools/dogfood/engine-ran.sh dogfood-report.json <ENGINE_OUT>
#
# The engine that judged the tests is the one they test. So its verdict is compared
# with what the tests themselves came to, and a green one without a run is no pass.
set -euo pipefail
report="${1:?the report af ci wrote with --report-json}" out="${2:?the directory engine.sh wrote to}"
verdict="$(jq -r '[.Checks[]? | select(.Name == "engine-tests") | .Verdict] | join(",")' "$report")"
came="$(cat "$out/exit" 2> /dev/null || echo 'no result')"
echo "The report says '$verdict', and the tests ended with '$came'."
[ "$came" = 0 ] || { echo "::error::the engine's tests did not run to the end and pass"; exit 1; }
[ "$verdict" = pass ] || { echo "::error::the report does not say that the engine's tests passed"; exit 1; }
