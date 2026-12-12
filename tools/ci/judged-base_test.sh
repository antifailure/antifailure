#!/usr/bin/env bash
# judged-base_test.sh - Tests for judged-base.sh using throwaway git repos.
# Each case builds a repository with real commits and a fake `gh` that serves
# success SHAs from a file. Nothing touches the network.
#
# Cases:
# (1) Three pushes C1 C2 C3 on base B where only B has a success: prints B and
#     `git rev-list --count B..C3` is 3 (the middle two cancelled commits are
#     inside the range).
# (2) Successes list C2 first then B, head C3: prints C2.
# (3) Head itself C3 listed as success first, then B: skips C3, prints B.
# (4) Force push: success list holds only a commit on an unrelated history:
#     exit 1, prints nothing on stdout.
# (5) Empty list: exit 1.
# (6) gh fails: exit 1.
# (7) Listed sha not present in the checkout is skipped, next valid one used.

set -uo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
SCRIPT="$ROOT/tools/ci/judged-base.sh"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

pass=0
fail=0

expect() {
  local name="$1" want_code="$2" want_stdout="$3"
  shift 3
  local out code
  out="$("$@" 2>&1)"
  code=$?
  if [ "$code" -eq "$want_code" ] && [ "$out" = "$want_stdout" ]; then
    echo "ok   $name"
    pass=$((pass + 1))
  else
    echo "FAIL $name: wanted exit $want_code and stdout '$want_stdout', got exit $code: $out"
    fail=$((fail + 1))
  fi
}

expect_stderr_contains() {
  local name="$1" want_code="$2" want_stderr_substr="$3"
  shift 3
  local out code
  out="$("$@" 2>&1)"
  code=$?
  if [ "$code" -eq "$want_code" ] && [[ "$out" == *"$want_stderr_substr"* ]]; then
    echo "ok   $name"
    pass=$((pass + 1))
  else
    echo "FAIL $name: wanted exit $want_code and stderr containing '$want_stderr_substr', got exit $code: $out"
    fail=$((fail + 1))
  fi
}

# Build a fake gh that reads SHAs from FAKE_GH_SHAS file and exits with FAKE_GH_EXIT
# It handles: gh api <url> --jq <query>
# Name it "gh" so PATH lookup finds it
cat > "$WORK/gh" <<'EOF'
#!/usr/bin/env bash
set -uo pipefail
if [ -n "${FAKE_GH_EXIT:-}" ]; then
  exit "$FAKE_GH_EXIT"
fi
# Only respond to "gh api" calls
if [ "${1:-}" = "api" ]; then
  if [ -n "${FAKE_GH_SHAS:-}" ] && [ -f "$FAKE_GH_SHAS" ]; then
    cat "$FAKE_GH_SHAS"
  fi
  exit 0
fi
# For any other gh command, fail
exit 1
EOF
chmod +x "$WORK/gh"

# Helper to run judged-base with fake gh on PATH
run_judged_base() {
  PATH="$WORK:$PATH" FAKE_GH_SHAS="$1" FAKE_GH_EXIT="${2:-}" "$SCRIPT" "$3" "$4"
}

git_in() { git -C "$REPO" -c user.name=test -c user.email=test@example.invalid "$@"; }

# ============================================================
# Case 1: Three pushes C1 C2 C3 on base B where only B has success
# ============================================================
REPO="$WORK/repo1"
git init -q -b main "$REPO"
echo base > "$REPO/file"; git_in add file; git_in commit -q -m "base"
B="$(git_in rev-parse HEAD)"
echo c1 >> "$REPO/file"; git_in commit -q -am "C1"
C1="$(git_in rev-parse HEAD)"
echo c2 >> "$REPO/file"; git_in commit -q -am "C2"
C2="$(git_in rev-parse HEAD)"
echo c3 >> "$REPO/file"; git_in commit -q -am "C3"
C3="$(git_in rev-parse HEAD)"

# Only B in success list
echo "$B" > "$WORK/shas1.txt"

cd "$REPO" || exit 1
expect "case1: only base B succeeds, head C3" 0 "$B" \
  run_judged_base "$WORK/shas1.txt" "" "owner/repo" "$C3"

# Verify rev-list count B..C3 is 3
count="$(git rev-list --count "${B}..${C3}")"
if [ "$count" = "3" ]; then
  echo "ok   case1: rev-list count B..C3 = 3"
  pass=$((pass + 1))
else
  echo "FAIL case1: rev-list count B..C3 = $count, want 3"
  fail=$((fail + 1))
fi

# ============================================================
# Case 2: Successes list C2 first then B, head C3: prints C2
# ============================================================
REPO="$WORK/repo2"
git init -q -b main "$REPO"
echo base > "$REPO/file"; git_in add file; git_in commit -q -m "base"
B="$(git_in rev-parse HEAD)"
echo c1 >> "$REPO/file"; git_in commit -q -am "C1"
C1="$(git_in rev-parse HEAD)"
echo c2 >> "$REPO/file"; git_in commit -q -am "C2"
C2="$(git_in rev-parse HEAD)"
echo c3 >> "$REPO/file"; git_in commit -q -am "C3"
C3="$(git_in rev-parse HEAD)"

# C2 then B in success list (newest first)
printf "%s\n%s\n" "$C2" "$B" > "$WORK/shas2.txt"

cd "$REPO" || exit 1
expect "case2: C2 then B in successes, head C3 prints C2" 0 "$C2" \
  run_judged_base "$WORK/shas2.txt" "" "owner/repo" "$C3"

# ============================================================
# Case 3: Head C3 listed as success first, then B: skips C3, prints B
# ============================================================
REPO="$WORK/repo3"
git init -q -b main "$REPO"
echo base > "$REPO/file"; git_in add file; git_in commit -q -m "base"
B="$(git_in rev-parse HEAD)"
echo c1 >> "$REPO/file"; git_in commit -q -am "C1"
C1="$(git_in rev-parse HEAD)"
echo c2 >> "$REPO/file"; git_in commit -q -am "C2"
C2="$(git_in rev-parse HEAD)"
echo c3 >> "$REPO/file"; git_in commit -q -am "C3"
C3="$(git_in rev-parse HEAD)"

# C3 (head) then B in success list - should skip C3, print B
printf "%s\n%s\n" "$C3" "$B" > "$WORK/shas3.txt"

cd "$REPO" || exit 1
expect "case3: head C3 in successes first, then B prints B" 0 "$B" \
  run_judged_base "$WORK/shas3.txt" "" "owner/repo" "$C3"

# ============================================================
# Case 4: Force push - success list holds only commit on unrelated history
# ============================================================
REPO="$WORK/repo4"
git init -q -b main "$REPO"
echo base > "$REPO/file"; git_in add file; git_in commit -q -m "base"
B="$(git_in rev-parse HEAD)"
echo c1 >> "$REPO/file"; git_in commit -q -am "C1"
C1="$(git_in rev-parse HEAD)"
echo c2 >> "$REPO/file"; git_in commit -q -am "C2"
C2="$(git_in rev-parse HEAD)"

# Unrelated commit - create a separate repo to get a sha not in this history
UNRELATED_REPO="$WORK/unrelated"
git init -q -b main "$UNRELATED_REPO"
echo unrelated > "$UNRELATED_REPO/file"; git -C "$UNRELATED_REPO" -c user.name=test -c user.email=test@example.invalid add file
git -C "$UNRELATED_REPO" -c user.name=test -c user.email=test@example.invalid commit -q -m "unrelated"
UNRELATED_SHA="$(git -C "$UNRELATED_REPO" rev-parse HEAD)"

# The unrelated commit IS present in the checkout (as after a force push the
# old history can still be fetched), so only the ancestry test rejects it.
git -C "$REPO" fetch -q "$UNRELATED_REPO" HEAD
echo "$UNRELATED_SHA" > "$WORK/shas4.txt"

cd "$REPO" || exit 1
expect_stderr_contains "case4: force push - unrelated sha in successes" 1 "no successful CI run qualifies" \
  run_judged_base "$WORK/shas4.txt" "" "owner/repo" "$C2"

# ============================================================
# Case 5: Empty success list
# ============================================================
REPO="$WORK/repo5"
git init -q -b main "$REPO"
echo base > "$REPO/file"; git_in add file; git_in commit -q -m "base"
B="$(git_in rev-parse HEAD)"
echo c1 >> "$REPO/file"; git_in commit -q -am "C1"
C1="$(git_in rev-parse HEAD)"

: > "$WORK/shas5.txt"  # empty file

cd "$REPO" || exit 1
expect_stderr_contains "case5: empty success list" 1 "no successful CI runs found" \
  run_judged_base "$WORK/shas5.txt" "" "owner/repo" "$C1"

# ============================================================
# Case 6: gh fails (non-zero exit)
# ============================================================
REPO="$WORK/repo6"
git init -q -b main "$REPO"
echo base > "$REPO/file"; git_in add file; git_in commit -q -m "base"
B="$(git_in rev-parse HEAD)"
echo c1 >> "$REPO/file"; git_in commit -q -am "C1"
C1="$(git_in rev-parse HEAD)"

echo "$B" > "$WORK/shas6.txt"

cd "$REPO" || exit 1
expect_stderr_contains "case6: gh fails" 1 "gh api call failed" \
  run_judged_base "$WORK/shas6.txt" "1" "owner/repo" "$C1"

# ============================================================
# Case 7: Listed sha not present in checkout is skipped, next valid used
# ============================================================
REPO="$WORK/repo7"
git init -q -b main "$REPO"
echo base > "$REPO/file"; git_in add file; git_in commit -q -m "base"
B="$(git_in rev-parse HEAD)"
echo c1 >> "$REPO/file"; git_in commit -q -am "C1"
C1="$(git_in rev-parse HEAD)"
echo c2 >> "$REPO/file"; git_in commit -q -am "C2"
C2="$(git_in rev-parse HEAD)"

# Missing sha first, then B
printf "missing-sha-that-does-not-exist\n%s\n" "$B" > "$WORK/shas7.txt"

cd "$REPO" || exit 1
expect "case7: missing sha skipped, next valid B used" 0 "$B" \
  run_judged_base "$WORK/shas7.txt" "" "owner/repo" "$C2"

# ============================================================
echo
echo "judged-base: $pass passed, $fail failed"
[ "$fail" -eq 0 ]