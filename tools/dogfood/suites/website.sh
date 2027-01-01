#!/usr/bin/env bash
# The website's tests, the site API's tests, and what check:seo says of the built
# site, by the commands ci.yml's "www" job runs.
#
# In a copy of the checkout, because the build writes its output beside the source
# and other checks read this tree at the same time.
set -euo pipefail
cd "$(dirname "$0")/../../.."

scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
trap 'exit 143' INT TERM

# With the history, because the changelog and the dates in the sitemap come from
# it. The files are the ones here, so a change nobody has committed is tested.
git clone -q --shared --no-checkout . "$scratch/site"
git ls-files -z --cached --others --exclude-standard | while IFS= read -r -d '' f; do
  [ ! -e "$f" ] && [ ! -L "$f" ] || printf '%s\0' "$f"
done | tar -cf - --null -T - | tar -xf - -C "$scratch/site"
cd "$scratch/site"
git reset -q

failed=()
run() {
  local name="$1"
  shift
  if "$@" > "$scratch/$name" 2>&1; then
    echo "ok $name"
    grep -aE '^[#ℹ] (tests|skipped) [0-9]+$' "$scratch/$name" || true
  else
    echo "FAILED $name"
    failed+=("$name")
  fi
}
npm --prefix www ci --no-audit --no-fund > "$scratch/install" 2>&1 || { tail -20 "$scratch/install"; exit 1; }
npm --prefix api ci --no-audit --no-fund > "$scratch/install" 2>&1 || { tail -20 "$scratch/install"; exit 1; }

run website-tests npm --prefix www test
run site-api-tests npm --prefix api test
run website-build npm --prefix www run build
case " ${failed[*]-} " in
  *" website-build "*) ;;
  *) run check-seo npm --prefix www run check:seo ;;
esac

# What failed comes last, because the report keeps the end. check:seo prints
# several hundred lines that are fine.
for name in ${failed[@]+"${failed[@]}"}; do
  echo "== $name"
  if [ "$name" = check-seo ]; then
    grep -aE -A1 '^  FAIL ' "$scratch/$name" | cut -c1-600 || tail -20 "$scratch/$name"
  else
    cat "$scratch/$name"
  fi
done
[ ${#failed[@]} -eq 0 ]
