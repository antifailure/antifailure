#!/usr/bin/env bash
# Puts one bug from tools/dogfood/planted into this checkout, as a commit.
#
#   tools/dogfood/plant.sh migration-loses-data
set -euo pipefail

name="${1:?the name of a file in tools/dogfood/planted, without .patch}"
patch="tools/dogfood/planted/$name.patch"
[ -f "$patch" ] || { echo "no planted bug is called $name" >&2; exit 1; }

# A planted migration has no number of its own, because the next free one
# changes every time somebody adds a real migration.
last=0000
for file in web/packages/db/migrations/[0-9][0-9][0-9][0-9]_*.sql; do last="$(basename "$file" | cut -c1-4)"; done
next="$(printf '%04d' $((10#$last + 1)))"

if ! sed "s#migrations/NEXT_#migrations/${next}_#g" "$patch" | git apply --index -; then
  echo "::error::$name no longer applies. The code it breaks has moved, so make the patch again." >&2
  exit 1
fi
git -c user.name=planted -c user.email=planted@antifailure.test commit -q -m "Planted: $(head -1 "$patch")"
git show --stat --format='%s' HEAD
