#!/usr/bin/env bash
# The tests of every package under web/, as ci.yml's "control plane tests" runs
# them: in two halves, each with a Postgres of its own. ci.yml gives each half a
# machine, and here they run side by side.
set -euo pipefail
cd "$(dirname "$0")/../../.."
source tools/dogfood/suites/postgres.sh

scratch="$(mktemp -d)"
halves=()
# Every process below as well. npm does not take its tests with it, and tests that
# go on start another backup server after the cleanup.
stop() {
  local children child
  children="$(pgrep -P "$1" || true)"
  kill -KILL "$1" 2> /dev/null || true
  for child in $children; do stop "$child"; done
}
cleanup() {
  for pid in $(jobs -p); do stop "$pid"; done
  remove_postgres
  # The backup tests keep a server of their own for this checkout. On a machine
  # that is not thrown away it would stay.
  docker ps -aq --filter label=af.role=dr-test --filter "label=af.checkout=$PWD" | xargs -r docker rm -fv > /dev/null 2>&1 || true
  rm -rf "$scratch"
}
trap cleanup EXIT
trap 'exit 143' INT TERM

[ -d web/node_modules ] || npm --prefix web ci --no-audit --no-fund

for half in 1 2; do
  start_postgres "plane-$half" 1800
  AF_TEST_SHARD="$half/2" AF_SHARD_REPORT="$scratch/ran" \
    AF_TEST_DATABASE_URL="$POSTGRES_URL" AF_REQUIRE_DATABASE=1 \
    npm --prefix web test --workspaces --if-present > "$scratch/half-$half" 2>&1 &
  halves+=("$!")
done

# The counts of both first. Then the end of a half that failed, where Node lists
# the failing tests with their messages, so that nothing after it hides them.
failed=()
for half in 1 2; do
  status=0
  wait "${halves[$((half - 1))]}" || status=$?
  echo "half $half of 2 ended with $status"
  grep -aE '^[#ℹ] (tests|pass|fail|cancelled|skipped) [0-9]+$' "$scratch/half-$half" || true
  [ "$status" = 0 ] || failed+=("$half")
done

# A half that was told another number of halves would leave files unrun and pass.
( cd web && ls packages/*/test/*.test.ts apps/*/test/*.test.ts 2> /dev/null || true ) | sort > "$scratch/expected"
{ cat "$scratch"/ran/*.txt 2> /dev/null || true; } | sed '/^shard /d' | sort > "$scratch/got"
if [ ! -s "$scratch/expected" ] || ! diff "$scratch/expected" "$scratch/got" > "$scratch/diff"; then
  echo "not every test file under web/ ran exactly once:"
  head -10 "$scratch/diff"
  failed+=(files)
fi

for half in ${failed[@]+"${failed[@]}"}; do
  [ "$half" != files ] || continue
  echo "== half $half"
  if grep -qaE '^✖ failing tests:$' "$scratch/half-$half"; then
    awk '/^✖ failing tests:$/ { on = 1 } /^(ℹ|>|shard) / { on = 0 } on' "$scratch/half-$half"
  else
    tail -60 "$scratch/half-$half"
  fi
done
[ ${#failed[@]} -eq 0 ]
