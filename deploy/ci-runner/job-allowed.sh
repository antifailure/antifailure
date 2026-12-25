#!/usr/bin/env bash
# Says whether the job that is about to start may run on this machine. Only a
# pull request from a branch of this repository may.
#
# ci.yml sends everything else to GitHub's machines, but a pull request from a
# fork brings its own workflow file, which can ask for this machine by name. So
# the machine decides for itself, from the event GitHub sent. A workflow can
# change neither that file nor these variables before this has run: the runner
# gives this script none of the workflow's own `env:`.
#
# Exit 0 is yes. Anything else is no, with one line that says why.
set -uo pipefail
PATH=/usr/bin:/bin
export HOME=/nonexistent # jq reads a file from the home folder, which a job can write

# shellcheck disable=SC2016 # the dollars are jq's
answer="$(jq -r --arg event "${GITHUB_EVENT_NAME:-}" --arg repository "${GITHUB_REPOSITORY:-}" \
  --arg actor "${GITHUB_ACTOR:-}" --arg again "${GITHUB_TRIGGERING_ACTOR:-}" '
  "antifailure/antifailure" as $ours
  | [$actor, .sender.login, .pull_request.user.login] as $people
  | if $event != "pull_request" then "the event is \($event), and only pull_request may"
    elif $repository != $ours or .repository.full_name != $ours then "this is not \($ours)"
    elif .pull_request.head.repo.full_name != $ours or (.repository.id | type) != "number"
      or .pull_request.head.repo.id != .repository.id then "the pull request comes from a fork"
    elif any($people[]; type != "string" or . == "") then "the event does not say who started it"
    elif any($people[], $again; ascii_downcase | startswith("dependabot")) then "Dependabot started it or wrote it"
    else "yes" end' "${GITHUB_EVENT_PATH:-/nothing}" 2> /dev/null)" || answer="the event could not be read"
[ "$answer" != yes ] || exit 0
# An event name could carry a command for the log, so only plain letters are shown.
answer="$(printf '%s' "${answer:-the event is empty}" | tr -cd '[:alnum:] ,_/-' | cut -c1-120)"
echo "::error title=This job may not run on our CI machine::$answer. It has to run on ubuntu-latest."
exit 1
