#!/usr/bin/env bash
# Which slow deploy steps does this commit need?
#
# Planning the configuration takes 45 seconds and running the bootstrap job
# takes 54, and most commits change neither. This compares the commit production
# is serving with the commit being deployed and prints two lines:
#
#   config=true|false        something Terraform's configuration apply reads
#   migrations=true|false    something the bootstrap job runs
#
# The comparison starts at the LIVE commit rather than the previous one on
# main. A deploy that failed, was replaced in the queue or was rolled back
# leaves its migrations and settings undelivered, and the next deploy has to
# carry them.
#
# IT FAILS TOWARDS DOING THE WORK. No live commit, one this checkout does not
# have, one that is not an ancestor, or any git error prints both as true. A
# minute spent for nothing is cheaper than a revision without its schema.
#
#   changed-since.sh <live-sha-or-empty> <sha>

set -uo pipefail

live="${1:-}"
sha="${2:?the commit being deployed}"

everything() {
  echo "changed-since: $1, so nothing is skipped" >&2
  printf 'config=true\nmigrations=true\n'
  exit 0
}

# Prints true when any of the paths differ. git diff --quiet answers 0 for no
# difference and 1 for one. Any other status is an error, which counts as true.
differs() {
  if git diff --quiet "$from" "$to" -- "$@" 2>/dev/null; then echo false; else echo true; fi
}

[ -n "$live" ] || everything "no live commit is known"
cd "$(git rev-parse --show-toplevel)" || everything "this is not a git checkout"
from="$(git rev-parse --verify -q "${live}^{commit}")" || everything "live commit $live is not in this checkout"
to="$(git rev-parse --verify -q "${sha}^{commit}")" || everything "commit $sha is not in this checkout"
[ "$from" != "$to" ] || everything "$sha is already live and this is a redeploy"
git merge-base --is-ancestor "$from" "$to" || everything "live commit $live is not an ancestor of $sha"

printf 'config=%s\n' "$(differs infra/terraform deploy/cd/apply-config.sh tools/configguard)"
printf 'migrations=%s\n' "$(differs web/packages/db/migrations web/packages/db/src deploy/docker/bootstrap.mjs infra/terraform)"
