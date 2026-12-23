#!/usr/bin/env bash
# Runs one light runner: a container that takes one job and is then thrown away.
#
#   run.sh <number>     wait for a job and run it
#   run.sh check        the same container with check-job.sh in place of a job
#
# What a job gives up here is the point. It has no folder, cache or Docker of
# another job, no privileges, a network that reaches the internet and nothing
# near it, and a limit on memory and processors.
set -euo pipefail
which="${1:?a runner number, or check}"
home=/srv/af-ci/light
image=af-ci-runner:current # built here by ../install.sh, never pulled
mode=job
registration="$home/registration/$which"
if [ "$which" = check ]; then
  mode=check
  registration="$home/check"
fi
exec docker run --rm --init --stop-signal SIGINT --name "af-light-$which" \
  --network af-light --cap-drop ALL --cap-add SETUID --cap-add SETGID --cap-add KILL \
  --security-opt no-new-privileges \
  --cpus 4 --cpu-shares 512 --memory 8g --memory-swap 8g --pids-limit 2048 \
  -v /usr/local/lib/af-light:/af/scripts:ro \
  -v "$(readlink -f "$home/programs/current"):/af/programs:ro" \
  -v "$registration:/af/registration:ro" \
  --entrypoint /af/scripts/start.sh "$image" "$mode"
