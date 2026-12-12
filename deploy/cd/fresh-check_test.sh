#!/usr/bin/env bash
# Each row of the ordering table is a throwaway repository with real commits,
# and the decision is asked of it. Nothing here touches the network.
#
#   A then B           B is a child of A; live A, sha B            proceed
#   B finishes first   live B, sha A (the older commit)            superseded
#   redeploy           live B, sha B                               proceed
#   readyz down, head  live empty, sha is the head of main         proceed
#   readyz down, old   live empty, automatic, sha behind the head  refuse
#   readyz down, force live empty, manual, force true              proceed
#   readyz down, no   live empty, manual, force false              refuse
#   off the line      live C (a commit on another branch)          refuse
#   not a sha         live "unknown"                               refuse
#   unknown sha       live deadbeef, not in the repository         refuse
#   abbreviation      live is the 8 character prefix of A, sha B   proceed
#   bad sha           sha "not-a-sha"                              refuse

set -uo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
SCRIPT="$ROOT/deploy/cd/fresh-check.sh"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

pass=0
fail=0

expect() {
  local name="$1" want_code="$2" want_word="$3"
  shift 3
  local out code
  out="$("$@" 2>&1)"
  code=$?
  if [ "$code" -eq "$want_code" ] && [[ "$out" == "$want_word"* ]]; then
    echo "ok   $name: $out"
    pass=$((pass + 1))
  else
    echo "FAIL $name: wanted exit $want_code and '$want_word...', got exit $code: $out"
    fail=$((fail + 1))
  fi
}

# Build the repository: main has A then B. C sits on a side branch that never
# merged, so it is not on the line of main.
git_in() { git -C "$REPO" -c user.name=test -c user.email=test@example.invalid "$@"; }

REPO="$WORK/repo"
git init -q -b main "$REPO"
echo a > "$REPO/file"; git_in add file; git_in commit -q -m a
A="$(git_in rev-parse HEAD)"
echo b >> "$REPO/file"; git_in commit -q -am b
B="$(git_in rev-parse HEAD)"
git_in checkout -q -b side "$A"
echo c > "$REPO/other"; git_in add other; git_in commit -q -m c
C="$(git_in rev-parse HEAD)"
git_in checkout -q main

cd "$REPO" || exit 1

decide() { "$SCRIPT" decide "$@"; }

expect "A then B: live A, deploy B" 0 "proceed" decide "$B" "$A" "$B" workflow_run false
expect "B finished first: live B, deploy A" 10 "superseded" decide "$A" "$B" "$B" workflow_run false
expect "redeploy: live B, deploy B" 0 "proceed" decide "$B" "$B" "$B" workflow_run false
expect "readyz down, sha is head: proceed" 0 "proceed" decide "$B" "" "$B" workflow_run false
expect "readyz down, automatic, behind head: refuse" 1 "refuse" decide "$A" "" "$B" workflow_run false
expect "readyz down, manual with force: proceed" 0 "proceed" decide "$A" "" "$B" workflow_dispatch true
expect "readyz down, manual without force: refuse" 1 "refuse" decide "$A" "" "$B" workflow_dispatch false
expect "live not on main's line: refuse" 1 "refuse" decide "$B" "$C" "$B" workflow_run false
expect "live is not a sha: refuse" 1 "refuse" decide "$B" "unknown" "$B" workflow_run false
expect "live unknown to the repository: refuse" 1 "refuse" decide "$B" deadbeef "$B" workflow_run false
expect "abbreviated live sha: proceed" 0 "proceed" decide "$B" "${A:0:8}" "$B" workflow_run false
expect "sha is not a sha: refuse" 1 "refuse" decide not-a-sha "$A" "$B" workflow_run false

echo
echo "fresh-check: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
