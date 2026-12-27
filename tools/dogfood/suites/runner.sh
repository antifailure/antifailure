#!/usr/bin/env bash
# The runner's own tests, as ci.yml's "runner tests" runs them.
#
# In a network of its own, because Docker changes the machine's network and
# Chromium then drops what it was loading. Three tests drive real desktop
# applications, and on a Mac they would open TextEdit on the screen of whoever
# runs this. They are left out by name, as `just test-runner` does. On Linux they
# are skipped anyway.
set -euo pipefail
cd "$(dirname "$0")/../../../runner"
[ -d node_modules ] || npm ci --no-audit --no-fund
exec ../tools/ci/own-network.sh env AF_SKIP_DESKTOP=1 npm test
