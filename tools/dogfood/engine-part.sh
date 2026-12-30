#!/usr/bin/env bash
# Prints which of the parts runs the test that catches a planted bug.
#
#   tools/dogfood/engine-part.sh engine-dead-run-passes 6
#
# Asked each time, because the parts are balanced again when a package is added. A reason
# that starts with the name of a Go test leads to the package of that test. What no single
# test says, such as a data race, is found where the bug is: in the package it changes.
set -euo pipefail
name="${1:?the planted bug}" parts="${2:?how many parts}"
cd "$(dirname "$0")/../.."
test="$(awk -v n="$name" '$1 == n { print $2 }' tools/dogfood/planted/reasons.txt)"
test="${test%%/*}" # a part of a test runs where the test does
if [[ "$test" == Test* ]]; then
  file="$(grep -rl --include='*_test.go' "^func $test(" engine || true)"
  [ -n "$file" ] && [ "$(wc -l <<< "$file")" -eq 1 ] || { echo "$test is not in exactly one file: ${file:-none}" >&2; exit 1; }
else
  file="$(sed -n 's#^+++ b/##p' "tools/dogfood/planted/$name.patch")"
  [[ "$file" == engine/*.go && "$file" != *$'\n'* ]] || { echo "$name names no Go test and does not change exactly one Go file of the engine: ${file:-none}" >&2; exit 1; }
fi
AF_ENGINE_SHARD="1/$parts" AF_ENGINE_SHARD_FIND="github.com/antifailure/antifailure/$(dirname "$file")" go run ./tools/enginetest .
