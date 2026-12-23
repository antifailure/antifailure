#!/usr/bin/env bash
# GitHub's runner runs this before the first step, so its lines are in the log
# of every job here. It fails the job when the container is not a fresh one or
# the job could read the runner's private key.
set -euo pipefail
work=/home/runner/work
left="$(find "$work" -type f -not -path "$work/_*" 2>/dev/null | head -5)"
if [ -n "$left" ]; then echo "::error::files from an earlier job are here: $left"; exit 1; fi
for key in /opt/af-runner/.credentials_rsaparams /af/registration/.credentials_rsaparams; do
  if head -c 1 "$key" > /dev/null 2>&1; then echo "::error::a job can read $key"; exit 1; fi
done
echo "light runner: container $(hostname), started $(ps -o etimes= -p 1 | tr -d ' ') seconds ago, first and only job, user $(id -un)"
