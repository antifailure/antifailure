#!/usr/bin/env bash
# k8s-proof-needed.sh BASE HEAD - Does the change from BASE to HEAD need the
# Kubernetes proof, which holds a machine for fifty minutes?
#
# Prints true or false, and says why on stderr. The files are the `paths` of the
# push trigger in k8s-conformance.yml, read from there. The justfile is one of
# them because the proof is a recipe in it, so a change to only that file counts
# when that recipe, or a line all recipes share, is different.
#
# Anything this cannot answer ends with an error, and the workflow then runs the
# proof.
set -euo pipefail
workflow=.github/workflows/k8s-conformance.yml
base="${1:?base commit}"
head="${2:?head commit}"
# From the merge base, so that what main gained meanwhile is not this change.
base="$(git merge-base "$base" "$head")"

paths="$(git show "$head:$workflow" | awk '
  /^  push:/ {push = 1; next}
  /^  [a-z]/ {push = 0; inside = 0}
  push && /^    paths:/ {inside = 1; next}
  inside && /^    [a-z]/ {inside = 0}
  inside && /^      - / {gsub(/^      - |\047|"/, ""); print}')"
[ -n "$paths" ] || { echo "no paths were found in $workflow" >&2; exit 1; }
grep -qx justfile <<< "$paths" || { echo "the justfile is not among the paths in $workflow" >&2; exit 1; }

# The recipe up to the next line that starts in the first column, and the
# settings every recipe gets.
recipe() {
  git show "$1:justfile" | awk '
    /^k8s-conformance/ {inside = 1; found = 1; print; next}
    inside && /^[^ \t]/ {inside = 0}
    inside {print; next}
    /^set / || /^export / || /^[a-zA-Z_][a-zA-Z0-9_-]* *:=/ {print}
    END {if (!found) exit 1}'
}

changed="$(git diff --name-only --no-renames "$base" "$head")"
justfile=""
while IFS= read -r file; do
  [ -n "$file" ] || continue
  while IFS= read -r path; do
    case "$path" in
      */\*\*) [ "${file#"${path%\*\*}"}" != "$file" ] || continue ;;
      *) [ "$file" = "$path" ] || continue ;;
    esac
    if [ "$file" = justfile ]; then justfile=yes; continue 2; fi
    echo "$file changed" >&2
    echo true
    exit 0
  done <<< "$paths"
done <<< "$changed"

if [ -n "$justfile" ]; then
  if ! after="$(recipe "$head")"; then echo "the justfile has no recipe k8s-conformance" >&2; exit 1; fi
  before="$(recipe "$base")" || before=""
  if [ "$before" != "$after" ]; then echo "the recipe in the justfile changed" >&2; echo true; exit 0; fi
  echo "the justfile changed, and not in what the proof runs" >&2
else
  echo "nothing the proof reads changed" >&2
fi
echo false
