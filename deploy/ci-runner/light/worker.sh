#!/usr/bin/env bash
# Runs in place of GitHub's Runner.Worker. It refuses a second job in one
# container, then becomes the ordinary user for the job.
set -euo pipefail
taken=/run/af-job-taken # only root can write here, so no job can remove it
if [ -e "$taken" ]; then
  echo "this container already ran a job, so it takes no other" >&2
  exit 1
fi
: > "$taken"
exec setpriv --reuid=runner --regid=runner --clear-groups --no-new-privs \
  env -u RUNNER_ALLOW_RUNASROOT HOME=/home/runner USER=runner LOGNAME=runner \
  "$(dirname "$0")/Runner.Worker.program" "$@"
