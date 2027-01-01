#!/bin/sh
set -eu
trap "exit 129" HUP
trap "exit 130" INT
trap "exit 143" TERM
cd "$(dirname "$0")/../../.."
# Build the example and its test together inside the engine module, so the
# test can call internal/invariant without adding dependencies to the app.
build=$(mktemp -d engine/.orders.XXXXXXXX)
trap 'rm -rf "$build"' EXIT
cp examples/go-api/main.go engine/internal/invariant/testdata/orders/orders_test.go "$build/"
(cd "$build" && GOWORK=off go test -c -o orders.test .)

db=$(mktemp -d /tmp/af-orders.XXXXXXXX)
cleanup() {
  trap "" HUP INT TERM
  if [ -f "$db/data/postmaster.pid" ]; then
    pg_ctl -D "$db/data" -m immediate -w stop >/dev/null
  fi
  rm -rf "$db" "$build"
}
trap cleanup EXIT
PATH="$(pg_config --bindir):$PATH"
export PATH
initdb -D "$db/data" -U postgres --auth=trust --no-locale >/dev/null
pg_ctl -D "$db/data" -l "$db/log" -o "-h '' -k $db" -w start >/dev/null
env -i PATH="$PATH" ORDERS_SOCKET="$db" "$build/orders.test" -test.timeout=45s
