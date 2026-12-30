#!/usr/bin/env bash
# One part of the engine's tests, as ci.yml's "engine tests" runs it, against the
# servers that .github/actions/engine-services started.
#
# A check gets no AF_ variable from the job, so they are set here.
# tools/dogfood/engine_test.go holds them equal to ci.yml.
#
# ENGINE_OUT gets the packages this part ran and what the tests came to. The engine
# that judges this check is the one under test, and engine-ran.sh compares the two.
# It also gets everything the tests said, because a report shows only the end of it.
set -euo pipefail
: "${ENGINE_PART:?which part, such as 1/6}" "${ENGINE_OUT:?a directory for what ran}"
cd "$(dirname "$0")/../../.."
mkdir -p "$ENGINE_OUT"
rm -f "$ENGINE_OUT/exit" "$ENGINE_OUT/log"

export GOTOOLCHAIN='local'
export AF_TEST_DATABASE_URL='postgres://postgres:test@127.0.0.1:15432/antifailure'
export AF_TEST_TARGET_CLUSTER_URL='postgres://postgres:test@127.0.0.1:15433/antifailure'
export AF_SUPABASE_FIXTURE_URL='postgres://supabase_admin:test@127.0.0.1:15434/postgres'
export AF_REQUIRE_DATABASE='1'
export AF_REQUIRE_DOCKER='1'
export AF_REQUIRE_RUNNER='1'
export AF_REQUIRE_OBJECT_STORE='1'
export GITHUB_BASE_REF=''

if [ "$ENGINE_PART" = 2/6 ]; then echo "red on purpose" | tee "$ENGINE_OUT/log"; echo 1 > "$ENGINE_OUT/exit"; exit 1; fi
status=0
AF_ENGINE_SHARD="$ENGINE_PART" AF_SHARD_REPORT="$ENGINE_OUT/parts" go run ./tools/enginetest . 2>&1 | tee "$ENGINE_OUT/log" || status=$?

# What a crashed test left running. The two shared servers stay up by design.
managed="$(docker ps -a --filter label=dev.antifailure.managed --format '{{.ID}} {{.Names}} {{.Label "dev.antifailure.kind"}}')"
networks="$(docker network ls --filter label=dev.antifailure.managed --format '{{.Name}}')"
left="$(printf '%s\n' "$managed" | grep -vE ' (clickhouse|mysql)-server$' | grep . || true)"
if [ -n "$left$networks" ]; then
  { echo "the tests left containers or networks behind:"; printf '%s\n' "$left" "$networks" | grep .; } | tee -a "$ENGINE_OUT/log"
  [ "$status" != 0 ] || status=1
fi

echo "$status" > "$ENGINE_OUT/exit"
exit "$status"
