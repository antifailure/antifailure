# Sourced by both builds. Clear the previous result even if compilation fails.
start_build() {
  platform="$1"
  report="$out/probe-$platform-build.json"
  mkdir -p "$out"
  rm -f "$report"
}

# Only pass fixed setup instructions, never paths or compiler output.
blocked() {
  printf '%s\n' "Blocked: $1" >&2
  (set -C; printf '{"platform":"%s","outcome":{"verdict":"blocked","cause":"environment-incomplete","detail":"%s"},"steps":[]}\n' \
    "$platform" "$1" > "$report")
  echo "Report: $report" >&2
  exit 1
}
