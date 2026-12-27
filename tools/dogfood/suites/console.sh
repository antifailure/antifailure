#!/usr/bin/env bash
# The console's own unit tests, as ci.yml's "www" job runs them.
set -euo pipefail
cd "$(dirname "$0")/../../../console"
[ -d node_modules ] || npm ci --no-audit --no-fund
exec npm test
