#!/usr/bin/env bash
# Leaves the next job a clean Docker daemon and an empty /tmp. Images and build
# cache stay, because they are what makes this runner warm.
#
# It runs after every job and when the container starts. A failure here is a
# line in the log and never a failed job.
set -uo pipefail

# Everything below deletes, so it only ever runs inside the runner image. On a
# host this file is absent and the script does nothing.
if [ ! -f /etc/af-ci-runner-container ]; then
  echo "af-job-hook: this is not a CI runner container, so nothing was removed"
  exit 0
fi

containers="$(docker ps -aq 2>/dev/null)"
if [ -n "$containers" ]; then
  # shellcheck disable=SC2086 # one id per word
  docker rm -fv $containers > /dev/null 2>&1 || echo "af-job-hook: some containers would not go"
fi
docker volume prune -af > /dev/null 2>&1 || echo "af-job-hook: volumes were not pruned"
docker network prune -f > /dev/null 2>&1 || echo "af-job-hook: networks were not pruned"

# What no job has used for a week goes, because unbounded is a full disk some
# months from now.
docker image prune -af --filter until=168h > /dev/null 2>&1 || true
docker buildx prune -af --filter until=168h > /dev/null 2>&1 || true

sudo find /tmp -mindepth 1 -maxdepth 1 -exec rm -rf {} + 2>/dev/null || true
exit 0
