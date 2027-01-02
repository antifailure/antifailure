#!/bin/sh
# Exercise the failure path without starting a database or a browser.
set -eu
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export PATH="$work:$PATH" TMPDIR="$work"
cat > "$work/docker" <<'EOF'
#!/bin/sh
case "$1" in
  run) echo demo-container ;;
  exec) exit 0 ;;
  port) echo 127.0.0.1:5432 ;;
  rm) echo "$*" >> "$TMPDIR/cleanup" ;;
  *) exit 1 ;;
esac
EOF
cat > "$work/go" <<'EOF'
#!/bin/sh
echo evidence > "$AF_CHECKOUT_REPORTS/report.md"
exit 42
EOF
chmod +x "$work/docker" "$work/go"
status=0
sh run.sh manual > "$work/output" || status=$?
test "$status" = 42
test "$(cat "$work/cleanup")" = "rm -f -v demo-container"
reports=$(sed -n 's/^Reports: //p' "$work/output")
test "$(cat "$reports/report.md")" = evidence
