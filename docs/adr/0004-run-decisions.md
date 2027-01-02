# Decide what to do next from the running copy

The change tells us where to start, not what happened. A passing page does
not prove a write happened, and a failed write can matter to a cached check.

1. In the engine, `scopePlan` validates names before starting the copy.
   `planForChange` supplies the default. App scope uses the full CI plan.
   A feature selects declared names, not commands built from user input.
2. In the runner, rank only adjacent independent tasks. Use the last completed
   dependent task, not whichever browser finished first. Keep persona locks,
   concurrency limits and result order. A visited URL never becomes a new task.
3. `ActionTree` chooses one action from a fresh snapshot. Keep retry state local
   to an agent. Compare page fingerprints and discard the remaining choices on
   a mismatch. Recompute answers with the current identity. Never persist the
   snapshot or replay a verdict. Model recordings are separate; a change in
   the questions asked can require recording them again.
4. In the engine, `watchInvariants` compares expected writes before and after
   tasks and watches forbidden rows during them. `runTree.afterTasks` selects
   extra work before command checks run. Keep required checks, explicit load
   settings and teardown independent of failures. Never include raw page text,
   request paths or row values in decision reasons.

Version 1 manifests still work. The new JSON fields are optional for readers.
Older runners lack action and ordering decisions. Exact selection now rejects
unknown names even in projects with only checks. A feature does not infer
prerequisites outside the group. Neither a retry nor an app run proves that
unlisted tasks work.

Test both sides of each decision with the same project. Change the reply,
not the task. See the runner decision and parallel execution tests and
`TestDecisionsUseTheCopyNotJustTheDiff` in the CLI tests.

## Try another view after a visitor task

When the engine starts a local copy for this run, the browser can keep
other navigation links it saw on the way. For example, a visitor task at
`/guide` says "View Maps or Places." Maps passes. If the page also offered
a link called Places in a navigation bar pointing to `/guide/places`, the
engine reads it while database checks are still watching. It does not
submit the form again or count a second pass.

A successful HTML reply can offer one more choice per path. A new view
like Gardens need not be in the task if the project explicitly permits
`GET /guide/*` in `load.safe_routes`. Otherwise the task must name it.
The link must be a plain link in a nav element, under the same starting
path, with a label matching the last part of the path. Unsafe routes,
previous visits and duplicate paths are skipped. A redirect ends the path.
An error can lead to query checks and a fresh run of command checks.
The report shows which choice led to which reply, not page contents.

This applies to signed-out web tasks on a new local copy with outside calls
blocked or mocked, without concurrent load. It accepts no database or the default
local Docker database. A configured source, hosted database or extra store
skips the alternatives. The report notes the skip, not a pass. The engine makes at most eight extra reads in three
seconds across the run, within the remaining task budgets. These are
anonymous HTTP reads, not browser clicks: no cookies, scripts or redirects.
Only the first 64 KiB of each reply can supply more links.

## Command observations

Keep command selection in `runTree.executeChecks`. Pass one plan to
`RunPlannedChecks` so the environment prepares redaction and checks declared
credentials across the selection before dispatch. Run ordinary commands in
manifest order. Only reorder a batch consisting entirely of independent
journey adapters. After each command, `Plan.Observe` records the adapter's
steps and can require the rest of the batch to ignore saved passes. Collect
query statistics after the last command to include writes from that batch.

To extend a journey, map additional actions to stable slots and implement
their transitions in the project adapter. Add facts to the engine only for
observations that need a shared selection rule. Test the choice and the
case where the observation is missing. Recreating an earlier prefix must
give the same facts, offers and state before the new action can count.
