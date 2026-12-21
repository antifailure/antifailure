#!/usr/bin/env bash
# Each case is a commit in a throwaway repository, and the real scripts are
# asked about it: which deploy steps it needs, and which commit a run deploys.
# Nothing here touches the network.

set -uo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
checked=0; failed=0

expect() {
  local name="$1" want="$2" got="$3"
  checked=$((checked + 1))
  if [ "$got" = "$want" ]; then echo "ok   $name"; else
    echo "FAIL $name: wanted '$want', got '$got'"; failed=$((failed + 1)); fi
}

git init -q -b main "$WORK/repo"
cd "$WORK/repo" || exit 1
git config user.name test; git config user.email test@example.com; git config core.hooksPath /dev/null
commit() { mkdir -p "$(dirname "$1")"; echo "$RANDOM$RANDOM" >> "$1"; git add -A; git commit -qm "$1"; git rev-parse HEAD; }
needs() { "$ROOT/deploy/cd/changed-since.sh" "$1" "$2" 2>/dev/null | tr '\n' ' '; }
both="config=true migrations=true "

base="$(commit web/apps/api/src/main.ts)"
code="$(commit web/apps/api/src/route.ts)"
expect "a change to the api needs neither step" "config=false migrations=false " "$(needs "$base" "$code")"
mig="$(commit web/packages/db/migrations/0002_x.sql)"
expect "a migration runs the bootstrap job" "config=false migrations=true " "$(needs "$code" "$mig")"
src="$(commit web/packages/db/src/migrate.ts)"
expect "the migration runner itself runs it too" "config=false migrations=true " "$(needs "$mig" "$src")"
boot="$(commit deploy/docker/bootstrap.mjs)"
expect "the bootstrap script runs it too" "config=false migrations=true " "$(needs "$src" "$boot")"
later="$(commit web/apps/api/src/route.ts)"
expect "a migration an earlier deploy never delivered is still owed" "config=false migrations=true " "$(needs "$code" "$later")"
guard="$(commit tools/configguard/main.go)"
expect "the configuration guard needs the configuration step" "config=true migrations=false " "$(needs "$later" "$guard")"
tf="$(commit infra/terraform/stacks/control-plane/production.tfvars)"
expect "a tfvars change needs both" "$both" "$(needs "$guard" "$tf")"
expect "no live commit needs both" "$both" "$(needs "" "$tf")"
expect "a live commit this checkout lacks needs both" "$both" "$(needs deadbeefdead "$tf")"
expect "a redeploy of the live commit does both" "$both" "$(needs "$tf" "$tf")"
expect "going backwards needs both" "$both" "$(needs "$later" "$code")"
git checkout -q -b side "$base"; side="$(commit web/apps/api/src/side.ts)"
expect "a live commit on another line needs both" "$both" "$(needs "$side" "$later")"

# resolve-commit.sh, against a fake GitHub.
mkdir -p "$WORK/bin"
cat > "$WORK/bin/gh" <<'FAKE'
#!/usr/bin/env bash
case "$2" in
  */compare/*) printf '%s\n' "$FAKE_STATUS" ;;
  */commits/*) printf '%s\n' "$FAKE_SHA" ;;
esac
FAKE
chmod +x "$WORK/bin/gh"
resolve() { env PATH="$WORK/bin:$PATH" REPO=o/r FAKE_SHA="$1" FAKE_STATUS="$2" "$ROOT/deploy/cd/resolve-commit.sh" "$3" 2>/dev/null; }

expect "the head of main resolves to itself" "$side" "$(resolve "$side" identical "")"
expect "a commit that is not on main is refused" "refused" "$(resolve "$side" ahead "$side" || echo refused)"
expect "a diverged commit is refused" "refused" "$(resolve "$side" diverged "$side" || echo refused)"
expect "an answer that is not a sha is refused" "refused" "$(resolve "not-a-sha" identical x || echo refused)"
git clone -q --no-local --depth 1 -b main "file://$WORK/repo" "$WORK/shallow"
git -C "$WORK/repo" config uploadpack.allowAnySHA1InWant true
cd "$WORK/shallow" || exit 1
expect "an earlier commit on main resolves in a shallow checkout" "$code" "$(resolve "$code" behind "${code:0:9}")"
expect "and is the tree that is checked out" "$code" "$(git rev-parse HEAD)"

# settled.sh, against a fake Azure and the same fake GitHub.
cat > "$WORK/bin/az" <<'FAKE'
#!/usr/bin/env bash
[ -n "$FAKE_NEWEST" ] || exit 1
printf '%s\n' "$FAKE_NEWEST"
FAKE
cat > "$WORK/bin/gh" <<'FAKE'
#!/usr/bin/env bash
[ -n "$FAKE_RUNS" ] || exit 1
while [ "$1" != --jq ]; do shift; done; jq -r "$2" <<<"$FAKE_RUNS"
FAKE
chmod +x "$WORK/bin/az" "$WORK/bin/gh"
settled() { env PATH="$WORK/bin:$PATH" REPO=o/r FAKE_NEWEST="$1" FAKE_RUNS="$2" "$ROOT/deploy/cd/settled.sh" "$code" rg app 9 2>/dev/null; }
mine="app--c${code:0:8}-101010"
ended() { printf '{"workflow_runs":[{"id":9,"conclusion":"success"},{"id":8,"conclusion":"%s"},{"id":7,"conclusion":"success"}]}' "$1"; }
expect "after a clean deploy the live commit stands" "$code" "$(settled "$mine" "$(ended success)")"
expect "after a rollback a newer revision exists, so it does not" "" "$(settled app--c99999999-111111 "$(ended success)")"
expect "after a configuration apply that never deployed it does not" "" "$(settled app--0000012 "$(ended success)")"
expect "after a failed deploy it does not" "" "$(settled "$mine" "$(ended failure)")"
expect "after a cancelled deploy it does not" "" "$(settled "$mine" "$(ended cancelled)")"
expect "when Azure does not answer it does not" "" "$(settled "" "$(ended success)")"
expect "when GitHub does not answer it does not" "" "$(settled "$mine" "")"

[ "$checked" -eq 25 ] || { echo "FAIL ran $checked checks, not 25"; exit 1; }
[ "$failed" -eq 0 ] || { echo "$failed of $checked failed"; exit 1; }
echo "changed-since: $checked checks passed"
