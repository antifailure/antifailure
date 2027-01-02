#!/usr/bin/env bash
# One part of the runner's tests, as ci.yml's "runner tests" runs it.
#
# In a network of its own, because Docker changes the machine's network and
# Chromium then drops what it was loading. Three tests drive real desktop
# applications, and on a Mac they would open TextEdit on the screen of whoever
# runs this. They are left out by name, as `just test-runner` does. On Linux they
# are skipped anyway.
#
# RUNNER_OUT gets the files this part ran, what the tests came to and everything they
# said. engine-ran.sh compares what they came to with the verdict in the report.
set -euo pipefail
: "${RUNNER_PART:?which part, such as 1/4}" "${RUNNER_OUT:?a directory for what ran}"
cd "$(dirname "$0")/../../../runner"
mkdir -p "$RUNNER_OUT"
rm -f "$RUNNER_OUT/exit" "$RUNNER_OUT/log"
[ -d node_modules ] || npm ci --no-audit --no-fund

status=0
../tools/ci/own-network.sh env AF_SKIP_DESKTOP=1 AF_RUNNER_PART="$RUNNER_PART" AF_RUNNER_PART_REPORT="$RUNNER_OUT/parts" \
  npm test 2>&1 | tee "$RUNNER_OUT/log" || status=$?
echo "$status" > "$RUNNER_OUT/exit"
exit "$status"
