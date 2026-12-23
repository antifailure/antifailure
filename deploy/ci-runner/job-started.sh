#!/usr/bin/env bash
# GitHub's runner runs this before anything else of a job. A job that may not
# run here is ended.
#
# Failing is not enough for that. A step with `if: always()` runs after a hook
# that failed, so the runner's worker, which would start that step, is killed.
# For the same reason nothing may end this script early: no signal, and no
# command that fails, although the runner starts it with `bash -e`.
trap '' INT TERM HUP
set +eu
PATH=/usr/bin:/bin
here="${BASH_SOURCE[0]%/*}"

worker_of() {
  local pid=$$
  while pid="$(awk '/^PPid:/ {print $2}' "/proc/$pid/status" 2> /dev/null)" && [ "${pid:-0}" -gt 1 ]; do
    if tr '\0' ' ' < "/proc/$pid/cmdline" 2> /dev/null | grep -q 'Runner\.Worker'; then echo "$pid"; return; fi
  done
}
runs() { case "$(awk '/^State:/ {print $2}' "/proc/$1/status" 2> /dev/null)" in '' | Z | X) return 1 ;; esac; }

end_job() {
  local worker
  worker="$(worker_of)"
  sleep 1 # so that the line that says why reaches the live log
  if [ -n "$worker" ]; then
    kill -KILL "$worker"
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      runs "$worker" || exit 1 # nothing is left that could start a step
      sleep 0.2
    done
  fi
  # The worker was not found or is still there. Everything this user runs goes,
  # and if even that fails this never returns, so no step can start.
  kill -KILL -1
  while :; do sleep 60; done
}

"$here/job-allowed.sh" || end_job
# Only the light runners have this one.
if [ -e "$here/container-is-fresh.sh" ]; then "$here/container-is-fresh.sh" || end_job; fi
exit 0
