#!/usr/bin/env bash
# Prints which of the parts runs the test that catches a planted bug.
#
#   tools/dogfood/runner-part.sh runner-flaky-is-a-pass 4
#
# Asked each time, because the parts are balanced again when a test file is added. The
# reason of a runner bug is the name of the test that has to fail.
set -euo pipefail
name="${1:?the planted bug}" parts="${2:?how many parts}"
cd "$(dirname "$0")/../../runner"
test="$(awk -v n="$name" '$1 == n { sub(/^[^ ]+ +/, ""); print }' ../tools/dogfood/planted/reasons.txt)"
[ -n "$test" ] || { echo "planted/reasons.txt has no reason for $name" >&2; exit 1; }
file="$(grep -lF -- "test('$test'" test/*.test.ts || true)"
[ -n "$file" ] && [ "$(wc -l <<< "$file")" -eq 1 ] || { echo "the test '$test' is not in exactly one file: ${file:-none}" >&2; exit 1; }
exec node scripts/part.mjs --find "$file" "$parts" test/*.test.ts
