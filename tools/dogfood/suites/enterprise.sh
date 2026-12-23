#!/usr/bin/env bash
# The enterprise Go module, as ci.yml's "enterprise go module" runs it, with a
# Postgres of its own. It never uses the server the golden is copied from: these
# tests make and drop databases.
set -euo pipefail
cd "$(dirname "$0")/../../.."

image="$(sed -n 's/^ *image: \(postgres:17-alpine@sha256:[0-9a-f]*\)$/\1/p' .github/workflows/dogfood.yml)"
image="${image%%$'\n'*}"
[ -n "$image" ] || { echo "dogfood.yml names no Postgres image"; exit 1; }

scratch="$(mktemp -d)"
db=""
cleanup() {
  [ -z "$db" ] || docker rm -fv "$db" > /dev/null 2>&1 || true
  rm -rf "$scratch"
}
trap cleanup EXIT
trap 'exit 143' INT TERM

# It does not wait for the disk. Its data is thrown away, and these tests drop
# hundreds of databases, each of which makes Postgres write everything out first.
# With the disk shared with other jobs that took three packages past their 15
# minutes, and without it they need 91 seconds on the same machine.
#
# It ends by itself after 25 minutes, later than this check may take. A process
# that is killed outright runs no trap, and a sweep by label could take the
# server of another job on this machine.
db="$(docker run -d --rm --label antifailure.dogfood-suite=enterprise -e POSTGRES_PASSWORD=test -e POSTGRES_DB=antifailure \
  -p 127.0.0.1::5432 --entrypoint timeout "$image" 1500 docker-entrypoint.sh postgres \
  -c fsync=off -c synchronous_commit=off -c full_page_writes=off)"
address="$(docker port "$db" 5432/tcp)"
address="${address%%$'\n'*}"
for _ in $(seq 60); do
  # Over TCP: while the image sets itself up it answers on its socket only.
  if docker exec "$db" pg_isready -q -h 127.0.0.1 -U postgres; then ready=1; break; fi
  sleep 1
done
[ "${ready:-}" = 1 ] || { echo "Postgres did not start in a minute"; docker logs --tail 20 "$db"; exit 1; }

export AF_TEST_DATABASE_URL="postgres://postgres:test@$address/antifailure"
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
