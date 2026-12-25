#!/usr/bin/env bash
# Runs k8s-proof-needed.sh on throwaway repositories with the real workflow and
# the real justfile.
set -uo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
cd "$dir" || exit 1
git init -q -b main
git config user.name test
git config user.email test@example.com
git config commit.gpgsign false
mkdir -p .github/workflows engine/internal/runtime/k8s engine/cmd/af-proxy engine/cmd/af-proxy-other tools docs
cp "$root/.github/workflows/k8s-conformance.yml" .github/workflows/
cp "$root/justfile" justfile
touch engine/internal/runtime/k8s/pod.go engine/cmd/af-proxy/main.go engine/cmd/af-proxy-other/main.go tools/runtimeproof.py docs/a.md
git add -A
git commit -qm base
failed=0

# The workflow asks on a push and on a pull request, each with its own list.
list() { awk -v on="$1" '$0 == "  " on ":" {i = 1; next} /^  [a-z]/ || /^[a-z]/ {i = 0} i && /^      - / {print}' .github/workflows/k8s-conformance.yml; }
if [ -n "$(list push)" ] && [ "$(list push)" = "$(list pull_request)" ]; then echo "ok   both triggers have the same paths"; else echo "FAIL the two triggers have different paths"; failed=1; fi

check() { # <true|false|error> <what> <command that changes the tree>
  local got
  git checkout -q -B change main
  (eval "$3")
  git add -A
  git commit -q --allow-empty -m change
  got="$("$root/tools/ci/k8s-proof-needed.sh" main HEAD 2> /dev/null)" || got=error
  if [ "$got" = "$1" ]; then echo "ok   $2: $got"; else echo "FAIL $2: got $got, want $1"; failed=1; fi
}
check false "nothing" true
check false "a page" 'echo x >> docs/a.md'
check true "the runtime" 'echo x >> engine/internal/runtime/k8s/pod.go'
check true "a new file deeper in the runtime" 'mkdir engine/internal/runtime/k8s/a; echo x > engine/internal/runtime/k8s/a/b.go'
check true "a runtime file that was removed" 'git rm -q engine/internal/runtime/k8s/pod.go'
check true "a proxy file that moved away" 'git mv engine/cmd/af-proxy/main.go docs/main.go'
check false "a folder whose name begins the same" 'echo x >> engine/cmd/af-proxy-other/main.go'
check true "the reader of the verdicts" 'echo x >> tools/runtimeproof.py'
check true "the workflow" 'echo "# x" >> .github/workflows/k8s-conformance.yml'
check false "another recipe" 'printf "\nsomething-else:\n    echo x\n" >> justfile'
check true "the recipe" 'awk "/^k8s-conformance/ {print; print \"    # x\"; next} {print}" justfile > j; mv j justfile'
check true "a line all recipes share" 'echo "export AF_X := \"1\"" >> justfile'
check true "another recipe and the runtime" 'printf "\nsomething-else:\n    echo x\n" >> justfile; echo x >> engine/internal/runtime/k8s/pod.go'
check error "the recipe is gone" 'grep -v "^k8s-conformance" justfile > j; mv j justfile'

# Main moved on in the runtime, and the branch did not touch it.
git checkout -q -B change main
echo x >> docs/a.md
git commit -qam change
git checkout -q main
echo x >> engine/internal/runtime/k8s/pod.go
git commit -qam main
got="$("$root/tools/ci/k8s-proof-needed.sh" main change 2> /dev/null)" || got=error
if [ "$got" = false ]; then echo "ok   only main changed the runtime: $got"; else echo "FAIL only main changed the runtime: got $got"; failed=1; fi
exit "$failed"
