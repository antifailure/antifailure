#!/usr/bin/env bash
# Says whether the scripts beside this one keep a fork out. Run it as the user a
# job runs as.
#
# GitHub's runner carries on when its hook is missing or cannot be read, and
# steps with `if: always()` then run. So this is asked before a runner starts.
set -uo pipefail
PATH=/usr/bin:/bin
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
no() { echo "guard-check: $1" >&2; exit 1; }

for script in job-started.sh job-allowed.sh; do
  [ -r "$here/$script" ] && [ -x "$here/$script" ] || no "$script is missing or cannot be run by $(id -un 2> /dev/null || id -u)"
  bash -n "$here/$script" || no "$script is not valid"
done

# allowed <number of the head repository>
allowed() {
  printf '{"repository":{"id":7,"full_name":"antifailure/antifailure"},"sender":{"login":"a"},"pull_request":{"user":{"login":"a"},"head":{"repo":{"id":%s,"full_name":"antifailure/antifailure"}}}}' "$1" \
    | GITHUB_EVENT_NAME=pull_request GITHUB_REPOSITORY=antifailure/antifailure GITHUB_ACTOR=a GITHUB_EVENT_PATH=/dev/stdin "$here/job-allowed.sh" > /dev/null 2>&1
}
allowed 7 || no "a pull request of our own is refused"
if allowed 8; then no "a pull request from a fork is let in"; fi
exit 0
