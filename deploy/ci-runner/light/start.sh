#!/usr/bin/env bash
# The first process in a light runner's container. It puts GitHub's runner
# together from a fresh copy and lets it take one job.
#
# The part that talks to GitHub runs as root, which here has almost no power,
# and the job runs as an ordinary user. That is what keeps the runner's private
# key from a job, which could otherwise pose as this runner and be sent the next
# one.
set -euo pipefail
mode="${1:?job or check}"
root=/opt/af-runner
umask 022
mkdir "$root" "$root/bin"
cp -r /af/programs/bin/. "$root/bin/"
ln -s /af/programs/externals "$root/externals"
mkdir -m 1777 "$root/_diag"

install -m 0644 /af/registration/.runner /af/registration/.credentials "$root/"
install -m 0600 /af/registration/.credentials_rsaparams "$root/"

# The runner starts bin/Runner.Worker for a job. worker.sh stands in its place
# and hands over to the real one as the ordinary user.
mv "$root/bin/Runner.Worker" "$root/bin/Runner.Worker.program"
install -m 0755 /af/scripts/worker.sh "$root/bin/Runner.Worker"
if [ "$mode" = check ]; then install -m 0755 /af/scripts/check-job.sh "$root/bin/Runner.Worker.program"; fi

setpriv --reuid=runner --regid=runner --clear-groups mkdir -p /home/runner/work

cd "$root"
export RUNNER_ALLOW_RUNASROOT=1 ACTIONS_RUNNER_HOOK_JOB_STARTED=/af/scripts/job-started.sh
if [ "$mode" = check ]; then
  ./bin/Runner.Worker spawnclient 0 0
  if ./bin/Runner.Worker spawnclient 0 0 > /dev/null 2>&1; then
    echo "WRONG: this container ran a second job"
    exit 1
  fi
  echo "right: a second job is refused"
  exit 0
fi
exec ./bin/Runner.Listener run --once
