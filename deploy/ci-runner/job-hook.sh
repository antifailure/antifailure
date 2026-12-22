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

# What the job started and did not wait for goes first. A cancelled job's tests
# are still running here, because GitHub's runner ends them only after this
# script. One went on making databases behind the cleanup below, and the next
# job on this runner was failed for leaking three it had never seen. The runner
# marks everything a job starts with RUNNER_TRACKING_ID.
keep=" $$ "
pid=$$
while pid="$(awk '/^PPid:/ {print $2}' "/proc/$pid/status" 2>/dev/null)" && [ "${pid:-0}" -gt 1 ]; do
  keep="$keep$pid "
done
for signal in TERM KILL; do
  left=""
  for environ in /proc/[0-9]*/environ; do
    pid="${environ#/proc/}"; pid="${pid%/environ}"
    case "$keep" in *" $pid "*) continue ;; esac
    if tr '\0' '\n' < "$environ" 2>/dev/null | grep -q '^RUNNER_TRACKING_ID=github_'; then left="$left $pid"; fi
  done
  [ -n "$left" ] || break
  # shellcheck disable=SC2086 # one id per word
  kill "-$signal" $left 2>/dev/null || true
  sleep 1
done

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
