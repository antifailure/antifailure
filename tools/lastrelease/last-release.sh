#!/usr/bin/env bash
# Judges an engine on code with three known bugs planted in it.
#
# On every pull request, from .github/workflows/engine-judge.yml:
#
#   last-release.sh touched      say yes when the pull request changes the engine
#   last-release.sh run          build its engine and run that on each bug
#   last-release.sh judge DIR    say whether it stopped, for the right reasons
#
# Every night on main, from .github/workflows/last-release.yml:
#
#   last-release.sh night        run a published af and main's on the same code
#
# THIS FILE, THE COMPARATOR AND THE PLANTED BUGS COME FROM MAIN. On a pull
# request it runs from a checkout of main, whatever branch the pull request
# names, and the change is only a second folder. So nobody can bring a judge of
# their own, and a change to the judge is judged by the one it replaces.
#
# THE THREE BUGS are one each that a workflow, the command line check and the
# access checks have to catch, each for a reason the other two cannot give. An
# engine that can only say pass looks fine on healthy code.
set -euo pipefail

part="${1:?touched, run, judge or night}"; shift
root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
work="${AF_LAST_RELEASE_WORK:-${RUNNER_TEMP:?}/last-release}"
plants=feature-failures-are-hidden,access-viewer-changes-roles,migration-opens-tenants
reasons=tools/dogfood/planted/reasons.txt
# What an engine is made of. The tools module is in the same workspace, so it can
# change which dependencies the engine is built with, and Go takes them from a
# vendor folder beside go.work when there is one.
made_of=(engine runner go.work go.work.sum vendor tools/go.mod tools/go.sum)
# And what judges it.
engine=("${made_of[@]}" tools/lastrelease tools/dogfood/planted tools/dogfood/plant.sh
  .github/workflows/engine-judge.yml .github/workflows/last-release.yml)
tree="$work/tree"
out="$work/results"

summary() { cat >> "${GITHUB_STEP_SUMMARY:-/dev/null}"; }
stop() {
  echo "::error title=Broken, nothing was judged::$*"
  printf '## Broken: nothing was judged\n\n%s\n' "$*" | summary
  exit 2
}

# fetch_head fetches the pull request's commit, which a fork's is not in the checkout.
fetch_head() {
  : "${HEAD_SHA:?the head of the pull request}"
  git fetch -q origin "$HEAD_SHA" || stop "The pull request's commit $HEAD_SHA could not be fetched."
}

touched() {
  local base names
  fetch_head
  # From where the change left main, and not from the branch it names.
  base="$(git merge-base HEAD "$HEAD_SHA")" || stop "$HEAD_SHA has nothing in common with main."
  names="$(git diff --name-only --no-renames "$base" "$HEAD_SHA" -- "${engine[@]}")"
  if [ -n "$names" ]; then
    printf 'This changes the engine or its judge:\n%s\n' "$names"
    echo "engine=yes" >> "$GITHUB_OUTPUT"
  else
    echo "Nothing to judge: the engine is the one on main."
    echo "engine=no" >> "$GITHUB_OUTPUT"
  fi
}

# code puts commit $1 with the three bugs in a folder of its own, on branch $2.
# The words of the bugs come from here and not from the commit.
code() {
  rm -rf "$work/tree" "$out"; mkdir -p "$out"
  git worktree prune
  git worktree add -q -f -B "$2" "$tree" "$1"
  git -C "$tree" checkout -q "$(git rev-parse HEAD)" -- tools/dogfood/planted tools/dogfood/plant.sh
}

# plant commits what the judge brings and then the bugs named in $@.
plant() {
  local bug
  git -C "$tree" -c user.name=judge -c user.email=judge@antifailure.test commit -q --allow-empty -am "What the judge brings"
  (cd "$tree" && for bug in "$@"; do tools/dogfood/plant.sh "$bug" || exit 1; done) ||
    stop "A planted bug no longer applies, so an engine would have nothing to catch."
}

# setup fills the source database from main, as in dogfood.yml, so that a
# migration in the change runs for the first time inside the copy.
setup() {
  (cd web && npm ci --no-audit --no-fund --ignore-scripts &&
    AF_MIGRATION_DATABASE_URL="$AF_STAGING_DATABASE_URL" npm run seed --workspace @antifailure/db)
  # af runs the manifest's auth.seed command on this machine, and it needs these.
  (cd "$tree/web" && npm ci --no-audit --no-fund --ignore-scripts)
  (cd "$tree" && go build -o "$work/af" ./engine/cmd/af)
}

own_runner() { (cd "$tree/runner" && npm ci --no-audit --no-fund && npx playwright install chromium); }

# check runs one engine once and leaves what it said in $1. The rest is how to
# call the engine.
#
# It is told nothing about the run on GitHub it is in, only the commit and the
# branch to compare with. af ci would add its report to the job's summary, where
# one about planted bugs would read as one about the change. And it refuses to run
# for a fork, which is right for a repository and not for this judge: the job has
# no secret, and an engine from a fork has to be judged like any other.
golden=""
check() {
  local to="$1" code=0 started=$SECONDS commit="${GITHUB_SHA:-}"; shift
  mkdir -p "$to"
  # shellcheck disable=SC2046
  (cd "$tree" && unset $(compgen -e | grep -E '^(GITHUB|RUNNER|ACTIONS)_') &&
    export GITHUB_BASE_REF=main GITHUB_SHA="$commit" &&
    { [ -n "$golden" ] || "$@" golden refresh --no-color; } &&
    "$@" ci --no-color --runner "$runner/src/main.ts" --report "$to/report.md" --report-json "$to/report.json") \
    > "$to/log" 2>&1 || code=$?
  echo "$code" > "$to/exit"
  echo "$(basename "$to"): exit $code after $((SECONDS - started))s"
}

run() {
  local merged clean bug
  fetch_head
  # What main would be with this change, whatever branch the pull request names.
  merged="$(git merge-tree --write-tree HEAD "$HEAD_SHA")" || stop "This change does not merge with main."
  merged="$(git -c user.name=judge -c user.email=judge@antifailure.test commit-tree "$merged" -p HEAD -p "$HEAD_SHA" -m "The change on main")"
  code "$merged" judged
  go build -o "$work/lastrelease" ./tools/lastrelease
  "$work/lastrelease" trim -file "$tree/antifailure.yaml"
  plant
  clean="$(git -C "$tree" rev-parse HEAD)"
  setup
  own_runner
  runner="$tree/runner"
  # The report names this commit, and the judge refuses one that names another.
  # Each bug has a run of its own, all from the one copy of the database.
  for bug in ${plants//,/ }; do
    git -C "$tree" reset -q --hard "$clean"
    plant "$bug"
    GITHUB_SHA="$HEAD_SHA" check "$out/$bug" "$work/af"
    golden=made
  done
}

judge() {
  local code=0
  mkdir -p "$work"
  go build -o "$work/lastrelease" ./tools/lastrelease
  "$work/lastrelease" judge -engine "$1" -head "${HEAD_SHA:?the head of the pull request}" \
    -plants "$plants" -reasons "$reasons" -summary "$work/verdict.md" || code=$?
  summary < "$work/verdict.md"
  return "$code"
}

# The release runs with a home of its own, and a runner of its own by path.
release_home="$work/home"
as_release() {
  env HOME="$release_home" DOCKER_CONFIG="${DOCKER_CONFIG:-$HOME/.docker}" \
    PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}" \
    PLAYWRIGHT_SKIP_BROWSER_GC=1 "$@"
}

# oldest reads tags and prints the oldest build of the last eight days, or the
# newest there is when all are older. A build somebody pinned stays for ever and is
# not what main is compared with.
oldest() {
  sort | awk -v since="build-$(date -u -d "${NOW:-now} - 8 days" +%Y%m%d)" \
    '{ last = $0 } !first && $0 >= since { first = $0 } END { if (first || last) print (first ? first : last) }'
}

# release downloads a published build that is older than this commit, and sets
# tag and commit.
#
# WHICH ONE. Every green commit on main is published within the hour, so the
# newest is often this very commit, and an engine always agrees with itself. One
# build of each of the last seven days is kept, and this takes the oldest, so a
# weaker engine stays red for a week and no night that failed leaves a gap. Each
# is named after the commit it was built from, and that commit is what is checked.
release() {
  tag="$(git ls-remote --tags --refs origin 'refs/tags/build-*' | sed 's|.*refs/tags/||' | oldest)"
  [[ "$tag" =~ ^build-[0-9]{8}-[0-9]{6}-([0-9a-f]{7})$ ]] || stop "origin has no published build. It answered: ${tag:-nothing}"
  local short="${BASH_REMATCH[1]}"
  mkdir -p "$release_home"
  # It refuses a download that does not match the published checksums.
  as_release env -u GITHUB_PATH -u AF_PREFIX -u AF_BIN_DIR AF_NO_MODIFY_PATH=1 AF_VERSION="$tag" \
    sh install.sh || stop "$tag could not be downloaded and verified."
  commit="$(as_release "$release_home/.antifailure/bin/af" version -o json | jq -r .commit)"
  [[ "$commit" == "$short"* ]] || stop "$tag says it was built from ${commit:-nothing}."
  git merge-base --is-ancestor "$commit" HEAD || stop "$tag was built from $commit, which is not in main."
}

night() {
  local tag commit n who good code=0
  release
  if git diff --quiet "$commit" HEAD -- "${made_of[@]}"; then
    echo "Nothing to compare: the engine has not changed since $tag."
    printf '## Nothing to compare\n\nThe engine has not changed since %s.\n' "$tag" | summary
    return
  fi
  echo "Main's engine is compared with $tag."
  # From outside the checkout, or it would install the checkout's runner.
  (cd "$release_home" && as_release "$release_home/.antifailure/bin/af" runner install) || stop "The runner $tag shipped with could not be installed."

  code HEAD judged
  go build -o "$work/lastrelease" ./tools/lastrelease
  mkdir -p "$out/release" "$out/main"
  if ! (cd "$tree" && as_release "$release_home/.antifailure/bin/af" explain -o json) > "$work/explain.json" 2> "$work/explain.log"; then
    "$work/lastrelease" newer -file "$work/explain.json" || { cat "$work/explain.json"; stop "$tag cannot read main's manifest, and not because it is newer."; }
    cp "$work/explain.json" "$out/release/newer.json"
    git -C "$tree" checkout -q "$commit" -- antifailure.yaml
  fi
  # shellcheck disable=SC2086
  plant ${plants//,/ }
  setup
  # The release's own words for the planted bugs, and what was settled by then. A
  # release older than this check has no settled file.
  git show "$commit:$reasons" > "$work/reasons.txt"
  git show "$commit:tools/lastrelease/settled.txt" > "$work/settled.txt" 2> /dev/null || : > "$work/settled.txt"

  # The release goes first, while the runner in the checkout cannot run. Not every
  # part of af ci takes the path, and the others would pick that one.
  for who in release main; do
    if [ "$who" = main ]; then own_runner; fi
    good=0
    # Two good runs each, and a third when one caught less than it should.
    for n in 1 2 3; do
      if [ "$who" = release ]; then
        runner="$release_home/.antifailure/runner"
        check "$out/$who/run-$n" as_release "$release_home/.antifailure/bin/af"
        words="$work/reasons.txt"
      else
        runner="$tree/runner"
        check "$out/$who/run-$n" "$work/af"
        words="$reasons"
      fi
      if "$work/lastrelease" good -file "$out/$who/run-$n" -plants "$plants" -reasons "$words"; then good=$((good + 1)); fi
      if [ "$good" = 2 ]; then break; fi
    done
  done
  "$work/lastrelease" compare -release "$out/release" -engine "$out/main" -plants "$plants" \
    -reasons "$reasons" -reasons-in-release "$work/reasons.txt" \
    -settled tools/lastrelease/settled.txt -settled-in-release "$work/settled.txt" -summary "$work/verdict.md" || code=$?
  summary < "$work/verdict.md"
  return "$code"
}

"$part" "$@"
