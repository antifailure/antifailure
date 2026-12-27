# shellcheck shell=bash
# A Postgres of its own for a test suite. Source this from the repository root.
#
#   source tools/dogfood/suites/postgres.sh
#   trap remove_postgres EXIT; trap 'exit 143' INT TERM
#   start_postgres enterprise 1500      # sets POSTGRES_URL
#
# Never the server the golden is copied from: the suites make and drop databases.
# Each call starts another server on a free port, so suites and halves of one
# suite can run at the same time.

postgres_started=()

# start_postgres <suite> <seconds>. The server ends by itself after that long,
# which has to be later than the check may take. A check that is killed outright
# runs no trap, and a sweep by label could take the server of another job on the
# same machine.
#
# It does not wait for the disk. DROP DATABASE writes everything out first, and on
# a disk that other jobs use, suites spent their whole time limit on that. Nothing
# here has to survive a crash.
start_postgres() {
  local suite="$1" seconds="$2" image id address
  image="$(sed -n 's/^ *image: \(postgres:17-alpine@sha256:[0-9a-f]*\)$/\1/p' .github/workflows/dogfood.yml)"
  image="${image%%$'\n'*}"
  [ -n "$image" ] || { echo "dogfood.yml names no Postgres image"; return 1; }
  id="$(docker run -d --rm --label "antifailure.dogfood-suite=$suite" \
    -e POSTGRES_PASSWORD=test -e POSTGRES_DB=antifailure -p 127.0.0.1::5432 \
    --entrypoint timeout "$image" "$seconds" docker-entrypoint.sh postgres \
    -c fsync=off -c synchronous_commit=off -c full_page_writes=off)" || return 1
  postgres_started+=("$id")
  address="$(docker port "$id" 5432/tcp)" || return 1
  # shellcheck disable=SC2034 # read by the script that sources this
  POSTGRES_URL="postgres://postgres:test@${address%%$'\n'*}/antifailure"
  for _ in $(seq 60); do
    # Over TCP: while the image sets itself up it answers on its socket only.
    if docker exec "$id" pg_isready -q -h 127.0.0.1 -U postgres; then return 0; fi
    sleep 1
  done
  echo "Postgres did not start in a minute"
  docker logs --tail 20 "$id"
  return 1
}

remove_postgres() {
  [ ${#postgres_started[@]} -eq 0 ] || docker rm -fv "${postgres_started[@]}" > /dev/null 2>&1 || true
}
