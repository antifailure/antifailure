# changed

A push to main now cancels the CI run on the older head, so only the newest
head runs. A run is about seventeen jobs and the organization runs twenty at a
time, so several pushes minutes apart used to queue behind each other for twenty
minutes and none of them finished. Every head contains the commits before it,
so the newest run answers the same question. Pull requests keep their own group
per branch.

The 2026-09-08 note in `ci.yml` is rewritten, because the group per commit it
chose is what caused the queue. What that choice protected was a commit that
nothing judged and that no later commit judged either. That is still refused:
`tools/mainverdict` passes a cancelled push run only when a newer commit in the
window completed `success`, and refuses it at the tip, with only a failure above
it, or for any other conclusion that is not a verdict. `publish.yml` and
`cd.yml` act only on a `success` conclusion for the run's own sha, so a
cancelled sha never publishes or deploys and the next green head does.
`tools/cigate` still refuses a cancelled sha, and its message now says what is
usual on main. The `blocking lane` job is unchanged and still fails on any
needed job that was skipped or cancelled.

The commit range checks (authorship, sign-off and attribution) no longer start at
`github.event.before`, which can now be a commit whose run was cancelled and
that nothing judged. They start at the newest main commit whose CI push run
concluded success and is an ancestor of the one being checked, found by
`tools/ci/judged-base.sh`, so every commit a cancelled run would have covered is
checked by the next run. With no such commit, including after a force push to
unrelated history, the checks fail closed. A cancelled commit also stops
waiting once it is itself older than the grace, so a chain of old cancelled
commits under a tip that keeps being replaced is refused rather than waiting
forever.

`tools/mainverdict` also treats a commit with no CI run of its own as judged when a
newer commit completed `success`. A push of several commits starts one run, for
its head, and the head contains the rest. A no-run commit at the tip, or with no
successful commit above it, still refuses once it is older than the grace.
