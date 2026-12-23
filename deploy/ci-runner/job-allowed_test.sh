#!/usr/bin/env bash
# Runs job-allowed.sh against the events it must refuse and the one it lets in.
set -uo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
failed=0
ran=0

good='{"repository":{"id":7,"full_name":"antifailure/antifailure"},"sender":{"login":"somebody"},
  "pull_request":{"user":{"login":"somebody"},"head":{"repo":{"id":7,"full_name":"antifailure/antifailure"}}}}'

# check <yes|no> <what> <event name> <jq change to the good event> [VAR=value ...]
check() {
  local want="$1" what="$2" event="$3" change="$4" got=yes out
  shift 4
  jq "$change" <<< "$good" > "$dir/event.json"
  out="$(env -i GITHUB_EVENT_NAME="$event" GITHUB_REPOSITORY=antifailure/antifailure GITHUB_ACTOR=somebody \
    GITHUB_TRIGGERING_ACTOR=somebody GITHUB_EVENT_PATH="$dir/event.json" "$@" "$here/job-allowed.sh" 2>&1)" || got=no
  ran=$((ran + 1))
  if [ "$got" != "$want" ]; then echo "FAIL $what: got $got, want $want. $out"; failed=1; return; fi
  if [ "$got" = no ] && [ "$(wc -l <<< "$out")" -ne 1 ]; then echo "FAIL $what: not one line: $out"; failed=1; return; fi
  echo "ok   $what: $got ${out#*::*::}"
}

check yes "a branch of this repository" pull_request .
for event in pull_request_target workflow_run issue_comment schedule push workflow_dispatch repository_dispatch merge_group ''; do
  check no "the event '$event'" "$event" .
done
check no "a fork" pull_request '.pull_request.head.repo.full_name = "somebody/antifailure"'
check no "a fork whose name begins like ours" pull_request '.pull_request.head.repo.full_name = "antifailure/antifailure-2"'
check no "a fork with our name and its own number" pull_request '.pull_request.head.repo.id = 8'
check no "no numbers" pull_request 'del(.repository.id, .pull_request.head.repo.id)'
check no "a fork that was deleted" pull_request '.pull_request.head.repo = null'
check no "no pull request in the event" pull_request 'del(.pull_request)'
check no "another repository" pull_request '.repository.full_name = "somebody/else"'
check no "another repository in the variable" pull_request . GITHUB_REPOSITORY=somebody/else
check no "written by Dependabot" pull_request '.pull_request.user.login = "dependabot[bot]"'
check no "sent by Dependabot" pull_request '.sender.login = "dependabot[bot]"'
check no "Dependabot is the actor" pull_request . 'GITHUB_ACTOR=dependabot[bot]'
check no "run again by Dependabot" pull_request . 'GITHUB_TRIGGERING_ACTOR=dependabot[bot]'
check no "no actor" pull_request . GITHUB_ACTOR=
check no "no author" pull_request 'del(.pull_request.user)'
check no "no event file" pull_request . GITHUB_EVENT_PATH="$dir/none"
check no "no path to it" pull_request . GITHUB_EVENT_PATH=
check no "two events in one file" pull_request '., .'
check no "a name that carries a command" $'push\n::set-output name=x::y' .
printf '{"repository":' > "$dir/half.json"
check no "half an event" pull_request . GITHUB_EVENT_PATH="$dir/half.json"
: > "$dir/empty.json"
check no "an empty event" pull_request . GITHUB_EVENT_PATH="$dir/empty.json"
mkdir "$dir/home"
echo 'def any(f; g): false; def startswith(x): false;' > "$dir/home/.jq"
check no "a jq file in the home folder" pull_request '.sender.login = "dependabot[bot]"' HOME="$dir/home"
if [ "$(id -u)" != 0 ]; then
  jq . <<< "$good" > "$dir/closed.json"
  chmod 000 "$dir/closed.json"
  check no "an event that cannot be read" pull_request . GITHUB_EVENT_PATH="$dir/closed.json"
fi

# What an install and a start ask first: does the guard work at all.
guard() { # <yes|no> <what> <command that breaks a copy>
  local got=yes
  rm -rf "$dir/guard"
  mkdir "$dir/guard"
  cp "$here"/{job-started,job-allowed,guard-check}.sh "$dir/guard/"
  (cd "$dir/guard" && eval "$3")
  "$dir/guard/guard-check.sh" > /dev/null 2>&1 || got=no
  ran=$((ran + 1))
  if [ "$got" = "$1" ]; then echo "ok   guard-check, $2: $got"; else echo "FAIL guard-check, $2: got $got"; failed=1; fi
}
guard yes "as it is" true
guard no "no hook" 'rm job-started.sh'
guard no "a hook that is not valid" 'echo "if" >> job-started.sh'
guard no "no rule" 'rm job-allowed.sh'
guard no "a rule that cannot run" 'chmod 644 job-allowed.sh'
guard no "a rule that says yes to all" 'printf "#!/bin/bash\nexit 0\n" > job-allowed.sh'
guard no "a rule that says no to all" 'printf "#!/bin/bash\nexit 1\n" > job-allowed.sh'
if [ "$(id -u)" != 0 ]; then
  guard no "a hook that cannot be read" 'chmod 000 job-started.sh'
  guard no "a rule that cannot be read" 'chmod 000 job-allowed.sh'
fi

echo "job-allowed: $ran cases"
exit "$failed"
