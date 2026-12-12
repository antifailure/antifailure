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
