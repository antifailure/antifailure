#!/usr/bin/env bash
# Says whether the check caught a planted bug, and for the right reason.
#
#   tools/dogfood/caught.sh migration-loses-data failure
#
# Going red is not enough. A run that could not start is red too, so each bug
# names in planted/reasons.txt the finding that has to be in the report.
set -euo pipefail

name="${1:?the planted bug}"
outcome="${2:?what the check step came to}"
here="$(cd "$(dirname "$0")" && pwd)"
reason="$(awk -v n="$name" '$1 == n { sub(/^[^ ]+ +/, ""); print }' "$here/planted/reasons.txt")"
[ -n "$reason" ] || { echo "::error::planted/reasons.txt does not say how $name should be caught"; exit 1; }

if [ "$outcome" != failure ]; then
  echo "::error::MISSED: $name. The check came out '$outcome' with this bug in it: $(head -1 "$here/planted/$name.patch")"
  exit 1
fi
found="$(cat dogfood-report.md oracle-report.md 2>/dev/null | grep -E -m3 -- "$reason" || true)"
if [ -z "$found" ]; then
  echo "::error::WRONG REASON: the check went red on $name, and nothing in its report matches: $reason"
  exit 1
fi
echo "Caught $name:"
printf '%s\n' "$found"
