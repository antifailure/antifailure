#!/usr/bin/env bash
# The community edition carries nothing of the paid one: the two steps of
# ci.yml's "edition boundary binary". Both are made before either fails the check,
# because an import in the engine is also in the binary, and a report that stops
# at the first would never have shown that the second one works.
set -euo pipefail
cd "$(dirname "$0")/../../.."

# 0 is an import that must not be there, 1 is none, and anything else is a
# search that did not happen.
broken=0
status=0
grep -rn --include='*.go' 'antifailure/antifailure/ee' engine tools || status=$?
case "$status" in
  0) echo "an engine or tools package imports ee, which the community build does not have"; broken=1 ;;
  1) echo "no package under engine or tools imports ee" ;;
  *) echo "grep exited $status, so engine and tools were not searched"; exit 1 ;;
esac

out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
(cd engine && CGO_ENABLED=0 go build -o "$out/af" ./cmd/af)
# Each step goes to a file and is judged by its own status. Behind a pipe, a
# strings that failed reads as a binary with nothing in it, and a grep that
# found thousands of lines is killed when head has seen enough, which reads as
# having found none.
if ! strings "$out/af" > "$out/strings" || [ ! -s "$out/strings" ]; then
  echo "strings could not read the community binary, so it was not searched"
  exit 1
fi
status=0
grep -E 'antifailure/(antifailure/)?ee/' "$out/strings" > "$out/found" || status=$?
case "$status" in
  0) head -5 "$out/found"; echo "the community binary contains enterprise package paths"; broken=1 ;;
  1) echo "no enterprise symbols in the community binary" ;;
  *) echo "grep exited $status, so the community binary was not searched"; exit 1 ;;
esac
exit "$broken"
