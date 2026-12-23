#!/usr/bin/env bash
# The answers a target can give, and what the probe says about each.
#
# probe.sh asks curl for the page and judges what came back, and the reading
# it prints is what the status page shows the public. So the cases that matter
# are the ones where something came back and it was not the page: the transfer
# that was cut part way, the one that stalled until the time limit, the 200
# that says it is not ready. A probe that reads those as healthy puts a green
# bar over an outage, which is worse than having no status page.
#
# The case this file was written for is the first of those. curl reports a
# transfer that stopped early through its exit status and still prints the
# status line it was given, and the probe read the 200 and never looked at the
# exit status. The installer is checked for its first line, so an installer
# whose every download was being cut after a few hundred bytes read as
# operational, in 0 ms.
#
# Every case asserts the whole verdict, not only that the probe exited zero,
# and the healthy cases are here so that a probe which fails everything does
# not pass.
#
#   probe_test.sh
#
# Needs jq and bash. Reaches no network: curl is a stand in on PATH. Writes
# only under a temporary directory.

set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

pass=0
fail=0

# The stand in answers by address. For each it writes the body the probe asked
# for with -o, prints the status and the time the way -w does, and exits the
# way curl exits for that kind of answer. An address it does not know is a
# failed test rather than a failed probe, so it says so where the suite reads.
mkdir -p "$WORK/bin"
cat > "$WORK/bin/curl" <<'CURL'
#!/bin/sh
out=""
url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift ;;
    -m|--max-redirs|-w) shift ;;
    -*) ;;
    *) url=$1 ;;
  esac
  shift
done
answer() { # answer <status and seconds> <exit status> <body>
  printf '%s' "$3" > "$out"
  printf '%s' "$1"
  exit "$2"
}
case "$url" in
  https://whole.example/install.sh)
    answer '200 0.120' 0 '#!/bin/sh
# the installer, all of it
exit 0
' ;;
  # 18 is a transfer that closed with bytes still owed.
  https://cut.example/install.sh)
    answer '200 3.400' 18 '#!/bin/sh
# the inst' ;;
  https://ready.example/readyz)
    answer '200 0.050' 0 '{"ready":true,"commit":"0123abc"}' ;;
  # 28 is the time limit, reached with the body still arriving.
  https://stalled.example/readyz)
    answer '200 20.001' 28 '{"ready":true,"commit":"0123abc","checks":[' ;;
  https://unready.example/readyz)
    answer '200 0.060' 0 '{"ready":false,"commit":"0123abc"}' ;;
  https://missing.example/)
    answer '200 0.070' 0 '<html>a page, and not the one the target names</html>' ;;
  https://broken.example/)
    answer '502 0.040' 0 'bad gateway' ;;
  # 7 is a connection nothing accepted, and curl prints 000 for it.
  https://refused.example/)
    answer '000 0.003' 7 '' ;;
  *)
    echo "$url" >> "$AF_PROBE_TEST_UNKNOWN"
    exit 99 ;;
esac
CURL
chmod +x "$WORK/bin/curl"

target() { # target <id> <check> <url> [expect_body]
  jq -nc --arg id "$1" --arg check "$2" --arg url "$3" --arg expect "${4:-}" \
    '{id: $id, name: $id, group: "g", description: "d", url: $url, check: $check}
     + (if $expect == "" then {} else {expect_body: $expect} end)'
}

{
  target whole    http   https://whole.example/install.sh '#!/bin/sh'
  target cut      http   https://cut.example/install.sh   '#!/bin/sh'
  target ready    readyz https://ready.example/readyz
  target stalled  readyz https://stalled.example/readyz
  target unready  readyz https://unready.example/readyz
  target missing  http   https://missing.example/         '/_next/static/'
  target broken   http   https://broken.example/          '/_next/static/'
  target refused  http   https://refused.example/         '/_next/static/'
} | jq -s '.' > "$WORK/targets.json"

export AF_PROBE_TEST_UNKNOWN="$WORK/unknown"
: > "$AF_PROBE_TEST_UNKNOWN"
READINGS="$WORK/readings.jsonl"
PATH="$WORK/bin:$PATH" "$HERE/probe.sh" "$WORK/targets.json" > "$READINGS" 2> "$WORK/probe.err"
status=$?

expect() { # expect <description> <id> <jq expression that must be true of the reading>
  local got
  got="$(jq -c --arg id "$2" 'select(.id == $id)' "$READINGS")"
  if [ -n "$got" ] && jq -e "$3" <<<"$got" > /dev/null 2>&1; then
    pass=$((pass + 1)); echo "    ok   $1"
  else
    fail=$((fail + 1)); echo "    FAIL $1"
    echo "         the reading was: ${got:-nothing at all}"
  fi
}

echo
echo "  the probe ran"
if [ "$status" -eq 0 ] && [ ! -s "$AF_PROBE_TEST_UNKNOWN" ]; then
  pass=$((pass + 1)); echo "    ok   it exited zero and asked for nothing this suite does not answer"
else
  fail=$((fail + 1)); echo "    FAIL it exited $status, and asked for: $(tr '\n' ' ' < "$AF_PROBE_TEST_UNKNOWN")"
  cat "$WORK/probe.err"
fi
if [ "$(jq -s 'length' "$READINGS")" = "8" ] && [ "$(jq -s 'map(.id) | unique | length' "$READINGS")" = "8" ]; then
  pass=$((pass + 1)); echo "    ok   one reading for each of the eight targets"
else
  fail=$((fail + 1)); echo "    FAIL expected one reading for each of eight targets, got: $(jq -c '.id' "$READINGS" | tr '\n' ' ')"
fi

echo
echo "  a transfer that was cut part way is not the page"
expect "an installer cut after its first line is not ok" \
  cut '.ok == false'
expect "and the reading says the response did not arrive whole, with curl's own status" \
  cut '.detail == "answered 200 but the response did not arrive whole (curl exit 18)"'
expect "and it keeps the status the origin did send" \
  cut '.http_status == 200'
expect "a readiness answer still arriving at the time limit is not ok" \
  stalled '.ok == false'
expect "and it is not read as ready from the part that arrived" \
  stalled '.ready == null and .commit == ""'
expect "and the reading says so" \
  stalled '.detail == "answered 200 but the response did not arrive whole (curl exit 28)"'

echo
echo "  the answers the probe already read correctly, unchanged"
expect "an installer that arrived whole is ok" \
  whole '.ok == true and .http_status == 200 and .detail == ""'
expect "and its time is the time curl measured" \
  whole '.duration_ms == 120'
expect "a ready origin is ok, ready, and names its commit" \
  ready '.ok == true and .ready == true and .commit == "0123abc" and .duration_ms == 50'
expect "a 200 that says it is not ready is not ok" \
  unready '.ok == false and .ready == false and .detail == "answered 200 but not ready"'
expect "a 200 without the body the target names is not ok" \
  missing '.ok == false and .detail == "answered 200 without /_next/static/"'
expect "a 502 is not ok and is reported as one" \
  broken '.ok == false and .http_status == 502 and .detail == "HTTP 502"'
expect "a refused connection is no response" \
  refused '.ok == false and .http_status == 0 and .detail == "no response"'

echo
if [ "$fail" -gt 0 ]; then
  echo "status probe: $fail of $((pass + fail)) assertions FAILED"
  exit 1
fi
echo "status probe: $pass assertions passed"
