# Observer only: How long does it take to see a result and explain a failure?

Give each person only a filled-in copy of the [participant card](setup-participant.md).
Use a separate copy for each attempt. Replace every bracketed field and
check that the team, repository, check and branches match the assignment.
Supply the exact revisions, not just branch names. Keep this guide, answer
key, practice steps, comparison output and scoring rules private. If you
cannot supply the assigned access or resources, record the wait or stop.

On the first screen after sign-in, look for **See what failed**. It opens
the exact run, even if another repository has the same pull request number.
If the newest change is queued or running, leave the tab open. It follows
that run to completion and lists an earlier result separately. Otherwise,
the screen prefers the newest failure among the last 50 runs. If no check
failed, **Open result** shows a recent result instead. A job that stopped
before testing the app is not proof that the app broke.

**Runs** can list a newer comparison first. A branch ending in
` (side-effect baseline)` or ` (oracle baseline)` is not the assigned
change. Setup skips these comparisons. Match the run link, repository,
branch or pull request, check and verdict to the new job. Verify its commit
in the job output or report, especially after workflow installation. If
you cannot tie the run to that revision, don't score it.

For a new team with no results, choose **Connect GitHub** if available.
Select the test repository, review and merge the workflow GitHub proposes,
then open the change to test. Return to the original tab to watch for
a result, or go to **Runs**. You don't need to choose
a plan. For other ways to run checks, use the options below the shortcut.

## Record two separate trials

Use two different fixed groups of ten newcomers. Freeze both rosters before
access. Never replace slow participants or pool groups. Keep anonymous notes
locally, not in Git. Use one JSON array per group and run each separately:

```sh
node console/test/setup-times.mjs < onboarding.json
node console/test/setup-times.mjs < setup.json
```

These examples are invented and deliberately incomplete. They are not
evidence that anyone met either target. Use seconds, not minutes. Use null
for a milestone never reached or an attempt never started. Old rows with
only a yes/no help flag need the original observation notes. Don't guess.

Use the same prompt on every participant card. Don't
show the answer or these instructions. Use a known broken change and a
check that passes on its parent. Verify the new run on the intended server,
team, repository and change against the job output. Record first sight of
the actual app verdict, not a click, example, old run, queue, setup error
or local-only output. An app failure counts. Investigate unexpected passes
before scoring. The calculator cannot verify evidence or matching for you.

Allow normal UI and public docs. Record the first hint or other assistance
received as `helpAt` on the same clock as `result`, or null for none.
A request alone isn't help. Help at or before a milestone disqualifies it.
Keep timing through retries. Set the same stop rule before starting, for
example one hour per attempt or earlier abandonment. Record elapsed time,
waits by cause, evidence, last step and reason for stopping in your notes.

### Onboarding: two scores

Use hosted first, with no prior exposure. Omit `first` or set it to
`"hosted"`. Anyone who tried self-managed first has already seen the task,
even if their attempt is missing. Don't count them or replace them with a
new participant. Report the protocol error and leave the goals undecided.
Record request-to-access seconds
as `accessWait`, including time so far if still waiting. Set `hosted` to
null until signed in with access. Pending waits don't enter the wait median.
Start the ten-minute clock at first successful sign-in with access. Let it
run through reading, approvals, queues and builds. Record `result` and
`explained` separately. A correct explanation names the action, expected
and actual behavior, and evidence in the run. A later hint cannot undo an
earlier unaided result.

```json
[
  {
    "participant": "A", "group": "onboarding", "accessWait": 1200,
    "hosted": { "result": 590, "explained": 600, "helpAt": 595 }
  }
]
```

At 600 seconds inclusive, count unaided sightings (`metEightOfTen`) and
correct unaided explanations (`metExplanationEightOfTen`) independently.
Each needs eight of ten. Both decisions stay null until all ten sign in.
Signed-in dropouts count against both unreached goals. The result median
includes only observed results, even helped or late ones.

### Setup: matched hands-on time

Randomly assign five people to start on each system. Record actual order
in `first` as `hosted` or `selfManaged`. If neither attempt starts, keep
the row with both attempts and `first` null and `comparable` false. Use clean
teams without earlier runs or reused settings. Mark `comparable` true only
after checking equivalent machines, network, caches, team size, permissions,
base tools, revision, workflow, runner versions, trigger and verified
endpoints. Provide the same app and test, not a preconfigured service.
Don't compare a manual local run with hosted CI.

For each attempt start before the first system-specific action, including
sign-in or installation. Count active seconds through the verified result
or stop as `handsOn`. Include reading, thinking, configuring the database,
hostname, authentication, workflow and runner, reviewing changes and
troubleshooting. Exclude only passive waits and breaks. Log non-overlapping
intervals and count work during a build once. Use seconds since that
attempt started for `result` and `helpAt`, not seconds since sign-in.

```json
[
  {
    "participant": "B", "group": "setup", "first": "selfManaged", "comparable": true,
    "hosted": { "handsOn": 50, "result": 240, "helpAt": null },
    "selfManaged": { "handsOn": 1000, "result": 1200, "helpAt": null }
  }
]
```

Report both medians from the same completed pairs, counts of missing,
unfinished and helped attempts, and results by order from your notes.
Savings are 100 times the difference in medians divided by the self-managed
median. A zero or missing baseline gives no estimate. Unless all ten pairs
are comparable, balanced five each way, complete, unaided through result
and have positive active times, the estimate is descriptive only. Both
decisions stay null. Otherwise compare before rounding: hosted median at
most 70% of self-managed meets the 30% brief (`metBrief`); at most 5%
meets the 95% checklist (`metChecklist`). Report only what this group did.
