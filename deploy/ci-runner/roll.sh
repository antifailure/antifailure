#!/usr/bin/env bash
# Restarts large runners so that they take up a changed af-runner@.service, one
# after the other and never under a job. Run it where `gh` and `az` are signed in.
#
#   roll.sh <number>...     roll.sh 1 2 3
#
# A runner loses its label first, so our workflows give it nothing new. When its
# job is done it is restarted, and it gets the label back only when it is online
# and refuses a fork. A runner without the label still takes jobs that ask for
# GitHub's own labels, such as self-hosted, so when anything here fails the
# runner is stopped.
#
# Run one of these at a time, and no other run-command on the machine beside it.
# Azure takes one at a time, and a refused one would stop a healthy runner.
set -euo pipefail
api=repos/antifailure/antifailure/actions/runners
[ "$#" -gt 0 ] || { echo "which runners?" >&2; exit 2; }
wait="${ROLL_WAIT:-10}"

# One dropped connection is not a reason to stop a runner that has a job.
github() {
  local try
  for try in 1 2 3 4 5; do gh api "$@" && return 0; sleep "$((try * wait / 5))"; done
  return 1
}
# Azure refuses a second command beside the first, and connections drop. Every
# command here may run twice, because the runner has no job by then.
on_machine() {
  local try
  for try in 1 2 3 4 5; do
    az vm run-command invoke -g af-ci-runner -n af-ci --command-id RunShellScript --query 'value[0].message' -o tsv --scripts "$1" && return 0
    sleep "$((try * wait))"
  done
  return 1
}
# The runner's own .env could name another hook, so it must name none.
guard_is_on() {
  local said
  said="$(on_machine "docker exec -u 1001:1001 af-runner-$n sh -c '
    test \"\$ACTIONS_RUNNER_HOOK_JOB_STARTED\" = /af/hooks/job-started.sh && ! grep -qs RUNNER_HOOK /home/runner/actions/.env && /af/hooks/guard-check.sh && echo guard-is-on'")" || return 1
  case "$said" in *guard-is-on*) return 0 ;; *) echo "$said" >&2; return 1 ;; esac
}
n=""
give_up() {
  trap '' INT TERM HUP # the stop itself is not to be interrupted
  echo "af-ci-$n: $1. It is being stopped." >&2
  local said
  said="$(on_machine "systemctl disable --now af-runner@$n; systemctl is-active af-runner@$n | sed 's/^/state-/'")" || said=""
  case "$said" in
    *state-inactive* | *state-failed*) echo "af-ci-$n is stopped. Run this again for it when the cause is gone." >&2 ;;
    *) echo "af-ci-$n COULD NOT BE STOPPED. Stop it by hand now: systemctl disable --now af-runner@$n" >&2 ;;
  esac
  exit 1
}

for n in "$@"; do
  [[ "$n" =~ ^[0-9]+$ ]] || { echo "not a runner's number: $n" >&2; exit 2; }
  # Nothing has changed yet, so a failure up to here changes nothing either.
  id="$(github "$api?per_page=100" --jq ".runners[] | select(.name == \"af-ci-$n\") | .id")" || id=""
  [[ "$id" =~ ^[0-9]+$ ]] || { echo "GitHub did not name a runner af-ci-$n, so nothing was changed" >&2; exit 1; }
  labelled="$(github "$api/$id" --jq 'any(.labels[]; .name == "af-ci")')" \
    || { echo "GitHub did not say what labels af-ci-$n has, so nothing was changed" >&2; exit 1; }
  # From here on a runner may be without its label or half way through a start.
  trap 'give_up "roll.sh was interrupted"' INT TERM HUP
  if [ "$labelled" = true ]; then github -X DELETE "$api/$id/labels/af-ci" > /dev/null || give_up "its label could not be taken off"; fi
  labelled="$(github "$api/$id" --jq 'any(.labels[]; .name == "af-ci")')" || give_up "GitHub did not answer"
  [ "$labelled" = false ] || give_up "its label is still there"
  echo "af-ci-$n takes no new job of ours"

  # A job given out just before that shows as busy a moment later.
  quiet=0
  while [ "$quiet" -lt 3 ]; do
    sleep "$wait"
    busy="$(github "$api/$id" --jq .busy)" || give_up "GitHub did not say whether it has a job"
    if [ "$busy" = false ]; then quiet=$((quiet + 1)); else quiet=0; fi
  done

  on_machine "systemctl enable af-runner@$n; systemctl restart af-runner@$n; sleep 8" > /dev/null || give_up "the machine did not answer"
  # Asked twice, because a busy machine can need longer to start it.
  guard_is_on || { sleep "$wait"; guard_is_on; } || give_up "it does not refuse a fork"

  status=""
  for _ in $(seq 1 30); do
    status="$(github "$api/$id" --jq .status)" || give_up "GitHub did not say whether it is online"
    [ "$status" != online ] || break
    sleep "$wait"
  done
  [ "$status" = online ] || give_up "it did not come back"
  github -X POST "$api/$id/labels" -f 'labels[]=af-ci' > /dev/null || give_up "its label could not be put back"
  trap - INT TERM HUP
  echo "af-ci-$n is back, with the guard"
done
