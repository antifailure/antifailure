#!/usr/bin/env bash
# Builds the runner image and runs <count> of them on this machine. Run as root,
# and again whenever anything in this directory changes.
#
#   install.sh <count>
set -euo pipefail

count="${1:?how many runners}"
[ "$(id -u)" -eq 0 ] || { echo "run this as root" >&2; exit 1; }
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

docker build -t af-ci-runner:current "$here"

# Runners installed directly on the machine by the first layout. They share one
# Docker daemon, so they must not take jobs beside these.
for unit in $(systemctl list-unit-files --no-legend 'actions.runner.antifailure-antifailure.af-ci-*' | awk '{print $1}'); do
  systemctl disable --now "$unit"
done

install -m 0644 "$here/af-runner@.service" /etc/systemd/system/af-runner@.service
install -m 0755 "$here/idle.sh" /usr/local/bin/af-idle-deallocate
install -m 0755 "$here/storage.sh" /usr/local/bin/af-ci-storage
install -m 0644 "$here/af-ci-storage.service" /etc/systemd/system/af-ci-storage.service
systemctl daemon-reload
systemctl enable af-ci-storage 2>/dev/null
systemctl restart af-ci-storage

skipped=""
units=()
# Runners past the count are stopped, so a smaller number means fewer.
for unit in $(systemctl list-units --all --plain --no-legend 'af-runner@*' | awk '{print $1}'); do
  n="${unit#af-runner@}"; n="${n%.service}"
  if [ "$n" -gt "$count" ]; then systemctl disable --now "$unit" 2>/dev/null; fi
done
for i in $(seq 1 "$count"); do
  if [ ! -f "/home/runner/r$i/.runner" ]; then skipped="$skipped $i"; continue; fi
  chown -R 1001:1001 "/home/runner/r$i"
  units+=("af-runner@$i")
done
if [ "${#units[@]}" -gt 0 ]; then
  systemctl enable "${units[@]}" 2>/dev/null
  # All in one command, which systemd carries out side by side.
  systemctl restart "${units[@]}"
fi
[ -z "$skipped" ] || echo "not registered, so not started:$skipped (register.sh does that)"
systemctl list-units --no-legend 'af-runner@*' | awk '{print $1, $4}'
