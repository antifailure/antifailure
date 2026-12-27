#!/usr/bin/env bash
# The enterprise Go module, as ci.yml's "enterprise go module" runs it, with a
# Postgres of its own. It never uses the server the golden is copied from: these
# tests make and drop databases.
set -euo pipefail
cd "$(dirname "$0")/../../.."

source tools/dogfood/suites/postgres.sh

scratch="$(mktemp -d)"
trap 'remove_postgres; rm -rf "$scratch"' EXIT
trap 'exit 143' INT TERM
# With the disk shared with other jobs three packages went past their 15 minutes.
# On a server that does not wait for it they need 91 seconds on the same machine.
start_postgres enterprise 1500

export AF_TEST_DATABASE_URL="$POSTGRES_URL"
export AF_REQUIRE_DATABASE=1
export AF_COMPLIANCE_EVIDENCE_DIR="$scratch/evidence"
# Its own module, outside the workspace on purpose.
export GOWORK=off
cd ee/engine
go build ./...
go vet ./...
go test ./... -race -count=1 -timeout 15m
# A pack that wrote nothing passed without looking.
for f in soc2.md soc2.json hipaa.md hipaa.json coverage.md; do
  [ -s "$AF_COMPLIANCE_EVIDENCE_DIR/$f" ] || { echo "$f is missing or empty, so the compliance packs did not run"; exit 1; }
done
