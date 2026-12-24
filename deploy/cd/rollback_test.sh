#!/usr/bin/env bash
# The rollback runs against a fake Azure, a fake GitHub and a fake origin, in
# every state it can find production in. The assertion that matters in each case
# is where traffic ended up.

set -uo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
checked=0; failed=0
mkdir -p "$WORK/bin"

git init -q -b main "$WORK/repo"
cd "$WORK/repo" || exit 1
git config user.name test; git config user.email test@example.com; git config core.hooksPath /dev/null
git commit -q --allow-empty -m older; OLDER="$(git rev-parse HEAD)"
git commit -q --allow-empty -m good; GOOD="$(git rev-parse HEAD)"
git commit -q --allow-empty -m red; RED="$(git rev-parse HEAD)"
export OLDER GOOD RED
export R_OLDER="app--c${OLDER:0:8}-090000" R_GOOD="app--c${GOOD:0:8}-100000" R_RED="app--c${RED:0:8}-110000"

cat > "$WORK/bin/az" <<'FAKE'
#!/usr/bin/env bash
case "$*" in
  "containerapp ingress traffic show"*) cat "$STATE/serving" ;;
  "containerapp revision show"*) echo 2026-12-21T11:00:00+00:00 ;;
  "containerapp revision list"*)
    printf '2026-12-21T11:00:00+00:00\t%s\n' "$R_RED"
    printf '2026-12-21T12:00:00+00:00\tapp--cffffffff-120000\n'
    printf '2026-12-21T10:30:00+00:00\tapp--0000012\n'
    if [ "${ONLY_RED:-}" != yes ]; then
      printf '2026-12-21T09:00:00+00:00\t%s\n' "$R_OLDER"
      printf '2026-12-21T10:00:00+00:00\t%s\n' "$R_GOOD"
    fi ;;
  "containerapp ingress traffic set"*)
    n=$(( $(cat "$STATE/tries" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$STATE/tries"
    [ "$n" -gt "${SHIFT_FAILS:-0}" ] || exit 1
    for a in "$@"; do case "$a" in *=100) echo "${a%=100}" > "$STATE/serving" ;; esac; done ;;
  *) echo "unexpected az $*" >&2; exit 9 ;;
esac
FAKE
cat > "$WORK/bin/gh" <<'FAKE'
#!/usr/bin/env bash
[ "${GH_FAILS:-}" != yes ] || exit 1
case "$*" in
  *"/cd.yml/runs?"*"status=success"*)
    while [ "$1" != --jq ]; do shift; done
    jq -nr --arg e "${LAST_EVENT:-push}" --arg t "${LAST_TITLE:-a subject}" \
      "{workflow_runs:[{event:\$e,display_title:\$t}]} | $2" ;;
  *"/cd.yml/runs?"*) echo "${DEPLOYING:-0}" ;;
  *"/jobs?"*) while [ "$1" != --jq ]; do shift; done; jq -r "$2" <<<"$JOBS" ;;
  *"head_sha=$RED"*) while [ "$1" != --jq ]; do shift; done; jq -r "$2" <<<"$CI_RUNS" ;;
  *"head_sha=$GOOD"*) printf '%s\n' "${VERDICT-success}" ;;
  *) echo "unexpected gh $*" >&2; exit 9 ;;
esac
FAKE
cat > "$WORK/bin/curl" <<'FAKE'
#!/usr/bin/env bash
[ "${LIVE:-}" != silent ] || exit 7
r="$(cat "$STATE/serving")"; c="$RED"
[ "$r" != "$R_GOOD" ] || c="$GOOD"
if [ -n "${UNNAMED:-}" ] && [ "$r" = "$R_GOOD" ]; then
  [ "$UNNAMED" = empty ] && printf '{"ready":true,"version":"dev","commit":""}' || printf '{"ready":true}'
  exit 0
fi
[ "${LIVE:-}" != newer ] || c=1111111111111111111111111111111111111111
if [ "${SICK:-}" = yes ] && [ "$r" = "$R_GOOD" ]; then exit 22; fi
printf '{"ready":true,"commit":"%s"}' "$c"
FAKE
printf '#!/usr/bin/env bash\nexit 0\n' > "$WORK/bin/sleep"
chmod +x "$WORK/bin/"*

# case <name> <wanted exit> <wanted serving revision> <wanted words> [VAR=value...]
case_is() {
  local name="$1" code="$2" serving="$3" words="$4" got rc now; shift 4
  export STATE="$WORK/state"; rm -rf "$STATE"; mkdir "$STATE"; echo "$R_RED" > "$STATE/serving"
  got="$(env PATH="$WORK/bin:$PATH" REPO=o/r "$@" "$ROOT/deploy/cd/rollback.sh" run rg app "$RED" https://x.example 2>&1)"; rc=$?
  now="$(cat "$STATE/serving")"; checked=$((checked + 1))
  if [ "$rc" -eq "$code" ] && [ "$now" = "$serving" ] && grep -Fq -- "$words" <<<"$got"; then echo "ok   $name"; else
    echo "FAIL $name: exit $rc, serving $now"; sed 's/^/     /' <<<"$got"; failed=$((failed + 1)); fi
}
case_is "a red commit is replaced by the one before it, and the run is red" 1 "$R_GOOD" "Production was rolled back"
case_is "a transient refusal to move traffic is tried again" 1 "$R_GOOD" "Production was rolled back" SHIFT_FAILS=2
case_is "traffic that never moves is not called a rollback" 1 "$R_RED" "Rollback did not move traffic" SHIFT_FAILS=9
case_is "a newer live commit is left alone" 0 "$R_RED" "nothing to roll back" LIVE=newer
case_is "an origin that names no commit moves nothing" 1 "$R_RED" "what is live is unknown" LIVE=silent
case_is "no earlier deployed revision moves nothing" 1 "$R_RED" "No revision to roll back to" ONLY_RED=yes
case_is "an earlier commit that failed CI is not gone back to" 1 "$R_RED" "failed CI as well" VERDICT=failure
case_is "an earlier commit whose run was superseded is" 1 "$R_GOOD" "Production was rolled back" VERDICT=cancelled
case_is "a verdict that cannot be read moves nothing" 1 "$R_RED" "could not be read" GH_FAILS=yes
case_is "an unhealthy earlier revision asks for a person" 1 "$R_GOOD" "needs a person now" SICK=yes
# An earlier revision built with an empty AF_COMMIT names no commit. Traffic did
# move and it is serving, so that is a rollback, as it was before the gate began
# refusing such answers for a deploy.
case_is "an earlier revision that names an empty commit is rolled back to" 1 "$R_GOOD" "Production was rolled back" UNNAMED=empty
case_is "an earlier revision that names no commit at all is rolled back to" 1 "$R_GOOD" "Production was rolled back" UNNAMED=absent

# decide_is <name> <wanted> <jobs> [VAR=value...]
decide_is() {
  local name="$1" want="$2" jobs="$3" got; shift 3
  export STATE="$WORK/state"; rm -rf "$STATE"; mkdir "$STATE"; echo "$R_RED" > "$STATE/serving"
  got="$(env PATH="$WORK/bin:$PATH" REPO=o/r JOBS="$jobs" CI_RUNS='{"workflow_runs":[{"id":7,"conclusion":"failure"}]}' "$@" \
    "$ROOT/deploy/cd/rollback.sh" decide https://x.example 2>/dev/null | tr '\n' ' ')" || got="error"
  checked=$((checked + 1))
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: got '$got'"; failed=$((failed + 1)); fi
}
job() { printf '{"jobs":[{"name":"engine","conclusion":"%s"},{"name":"control plane","conclusion":"%s"},{"name":"enterprise","conclusion":"%s"}]}' "$1" "$2" "$3"; }
yes="red=$RED go=true "; no="go=false "; bad="$(job success failure success)"
decide_is "a red control plane on the live commit goes back" "$yes" "$bad"
decide_is "a red enterprise edition does too" "$yes" "$(job success success failure)"
decide_is "a red engine does not" "$no" "$(job failure success success)"
decide_is "cancelled jobs do not" "$no" "$(job cancelled cancelled cancelled)"
decide_is "a cancelled run does not" "$no" "$bad" CI_RUNS='{"workflow_runs":[{"id":7,"conclusion":"cancelled"}]}'
decide_is "a re-run that passed does not" "$no" "$bad" CI_RUNS='{"workflow_runs":[{"id":8,"conclusion":"success"},{"id":7,"conclusion":"failure"}]}'
decide_is "CI that has not finished does not" "$no" "$bad" CI_RUNS='{"workflow_runs":[]}'
decide_is "a deploy still on its way is waited for" "$no" "$bad" DEPLOYING=1
decide_is "a commit a person deployed stays" "$no" "$bad" LAST_EVENT=workflow_dispatch LAST_TITLE="by hand $RED"
decide_is "and so does one they named by a short sha" "$no" "$bad" LAST_EVENT=workflow_dispatch LAST_TITLE="by hand ${RED:0:8}"
decide_is "a run by hand for another commit protects nothing" "$yes" "$bad" LAST_EVENT=workflow_dispatch LAST_TITLE="by hand $GOOD"
decide_is "a run by hand that names no commit protects nothing" "$yes" "$bad" LAST_EVENT=workflow_dispatch LAST_TITLE="by hand "
decide_is "a pushed commit with that subject protects nothing" "$yes" "$bad" LAST_EVENT=push LAST_TITLE="by hand $RED"
decide_is "an origin that names no commit is an error, not a no" error "$bad" LIVE=silent
decide_is "GitHub not answering is an error, not a no" error "$bad" GH_FAILS=yes

[ "$checked" -eq 27 ] || { echo "FAIL ran $checked checks, not 27"; exit 1; }
[ "$failed" -eq 0 ] || { echo "$failed of $checked failed"; exit 1; }
echo "rollback: $checked checks passed"
