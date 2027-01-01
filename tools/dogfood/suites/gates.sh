#!/usr/bin/env bash
# The gates' own tests, as ci.yml's "engine lint and gate tests" runs them. Without
# -count=1 the cache answers for files these read outside tools/.
set -euo pipefail
cd "$(dirname "$0")/../../../tools"
exec go test ./... -count=1 -timeout 5m
