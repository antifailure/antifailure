#!/usr/bin/env bash
# Puts the scripts that keep forks out, and the unit that uses them, in place.
# Run as root. It restarts nothing: a runner takes them up at its next start,
# which is what roll.sh does.
set -euo pipefail
[ "$(id -u)" -eq 0 ] || { echo "run this as root" >&2; exit 1; }
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
lib=/usr/local/lib/af-ci
unit=/etc/systemd/system/af-runner@.service

setpriv --reuid=1001 --regid=1001 --clear-groups true
"$here/guard-check.sh"
# Written beside the old one and renamed, so a job never meets half a script.
put() { install -m "$1" "$2" "$3.new" && mv -f "$3.new" "$3"; }
install -d -m 0755 "$lib"
for script in job-allowed.sh job-started.sh guard-check.sh; do put 0755 "$here/$script" "$lib/$script"; done
setpriv --reuid=1001 --regid=1001 --clear-groups "$lib/guard-check.sh"
if [ -f "$unit" ] && [ ! -f "$unit.before-guard" ] && ! grep -q guard-check "$unit"; then cp -p "$unit" "$unit.before-guard"; fi
put 0644 "$here/af-runner@.service" "$unit"
systemctl daemon-reload
echo "the guard is in place, and runners take it up when they are started again"
