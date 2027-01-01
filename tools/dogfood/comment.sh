#!/usr/bin/env bash
# Writes what dogfood and our own test suites found into one comment on the pull
# request. Two jobs run it, each after its own part, and either can be first. AFTER is
# the part that has just ended: dogfood or suites.
set -euo pipefail

# Silence is the one answer this must never give. A reviewer who sees
# no comment cannot tell whether the check passed, failed, or never
# ran, and the first dogfood run in CI gave exactly that: it fell over
# on the seeder and said nothing here at all. So a run with no report
# posts the fact that it has no report.
#
# A draft is its own sentence, not that one. The check job above is
# skipped on a draft on purpose, so "did not get far enough" would be
# false, and a skipped job alone reads as passed in some views.
if [ "$DRAFT" = "true" ]; then
  mkdir -p report
  {
    echo "## Dogfood"
    echo
    echo "This pull request is a draft. The control plane starts no check on a"
    echo "draft, so dogfood did not run and says nothing about the change. It"
    echo "runs when the pull request is marked ready for review, and this"
    echo "comment is replaced then."
    echo
    echo "[This run]($RUN_URL)"
  } > report/dogfood-report.md
elif [ ! -f report/dogfood-report.md ] && [ "$AFTER" = suites ]; then
  mkdir -p report
  {
    echo "## Dogfood"
    echo
    echo "The check against the control plane has left no report. It is still"
    echo "running, or it did not get far enough. [This run]($RUN_URL)"
  } > report/dogfood-report.md
elif [ ! -f report/dogfood-report.md ]; then
  mkdir -p report
  {
    echo "## Dogfood"
    echo
    echo "This pull request's preview environment did not get far enough to"
    echo "produce a report, so there is nothing here about the change itself."
    echo "That is a failure of the pipeline rather than a verdict on the diff."
    echo
    echo "[What happened]($RUN_URL)"
  } > report/dogfood-report.md
fi

# Edited rather than appended. A pull request that is pushed to six
# times should carry one comment that is current, not six that
# disagree, and the marker is how the right one is found again.
marker='<!-- antifailure-dogfood -->'
{
  echo "$marker"
  cat report/dogfood-report.md
  if [ "$DRAFT" != "true" ]; then
    printf '\n---\n\n# Our own test suites\n\n'
    if [ -f suites/dogfood-report.md ]; then
      cat suites/dogfood-report.md
    elif [ "$AFTER" = dogfood ]; then
      echo "They have left no report yet. They start when the other tests of this commit have passed. [This run]($RUN_URL)"
    else
      echo "They did not get far enough to report. [What happened]($RUN_URL)"
    fi
  fi
} > body.md

# The marker AND the author, so the report is only ever written into
# the comment this job posted itself, and what the pull request says
# about the change is what the job wrote. GH_TOKEN above is this
# job's token, and what that token writes is always authored by
# github-actions[bot], so
# the two change together or the job never finds its own comment.
# tools/dogfood/comment_test.go runs this step and holds both.
existing=$(gh api "repos/$GITHUB_REPOSITORY/issues/$PR/comments" \
  --jq "[.[] | select(.user.login == \"github-actions[bot]\" and (.body | startswith(\"$marker\"))) | .id] | first // empty")
if [ -n "$existing" ]; then
  gh api --method PATCH "repos/$GITHUB_REPOSITORY/issues/comments/$existing" \
    -F body=@body.md > /dev/null
  echo "updated comment $existing"
else
  gh api --method POST "repos/$GITHUB_REPOSITORY/issues/$PR/comments" \
    -F body=@body.md > /dev/null
  echo "posted a new comment"
fi
