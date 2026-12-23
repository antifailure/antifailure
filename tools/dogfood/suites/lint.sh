#!/usr/bin/env bash
# The Go lint that ci.yml's "engine lint and gate tests" does, as one check.
#
# The linter is built from its source at the version ci.yml names, because
# neither dogfood machine carries it. tools/dogfood/suites_test.go holds the two
# versions together.
set -euo pipefail
cd "$(dirname "$0")/../../.."

version=v2.13.1
lint() { go run "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$version" "$@"; }

unformatted="$(gofmt -l engine tools)"
if [ -n "$unformatted" ]; then
  echo "These files are not formatted:"
  echo "$unformatted"
  exit 1
fi
(cd engine && go vet ./...)
# The linter adds lines to go.work.sum on a machine that has not downloaded its
# modules yet. It gets a copy of the workspace to write to, because the gates'
# tests read this checkout at the same time.
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
sed "s#\./#$PWD/#" go.work > "$scratch/go.work"
cp go.work.sum "$scratch/"
export GOWORK="$scratch/go.work"
# Each is a Go module of its own, and the linter reads one at a time. Both run
# before either can fail the check, so one report names every finding.
status=0
for module in engine tools; do
  (cd "$module" && lint run --timeout 15m) || status=1
done
exit "$status"
