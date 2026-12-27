#!/usr/bin/env bash
# Decides a required check that is made of other jobs.
#
#   NEEDS='${{ toJSON(needs) }}' tools/ci/required.sh [job that a website change may skip]...
#
# With AFTER_MERGE=true the answer already-tested, which only a push to the default
# branch gets, is a reason to skip as well.
#
# Every job has to say success. One exception: a job named here may be skipped
# when the job `changes` answered website-only, and `changes` is one of the jobs
# that have to say success. A job that is skipped for any other reason, cancelled,
# failed or missing keeps the check red. GitHub counts a skipped job as passed, so
# the reason is checked here and not trusted.
set -euo pipefail

allowed="$(printf '%s\n' "$@" | jq -R . | jq -sc 'map(select(. != ""))')"
printf '%s' "${NEEDS:?the results of the jobs}" | jq -r --argjson allowed "$allowed" --arg merged "${AFTER_MERGE:-false}" '
  if type != "object" or length == 0 then error("there are no jobs to judge") else . end
  | . as $all
  | (if $all.changes.outputs.answer == "website-only" then "this pull request changes only the website"
     elif $all.changes.outputs.answer == "already-tested" and $merged == "true" then "the pull request ran it before the merge"
     else null end) as $why
  | ($allowed - ($all | keys)) as $missing
  | if ($missing | length) > 0 then error("not among the jobs: " + ($missing | join(", "))) else . end
  | [to_entries[]
      | .key as $job
      | .value.result as $result
      | if $result == "success" then {ok: true, line: "\($job): success"}
        elif $result == "skipped" and $why != null and ($allowed | index($job)) != null
        then {ok: true, line: "\($job): not needed, because \($why)"}
        else {ok: false, line: "::error::\($job) came out \($result)"} end]
  | (.[].line), (if all(.ok) then empty else error("the check is made of jobs that did not all pass") end)'
