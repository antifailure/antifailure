# How long does it take to understand a failing check?

On the first screen after sign-in, look for **See what failed**. It opens
the exact run, even if another repository has the same pull request number.
If the newest run is queued or running, leave the tab open. It follows
that run to completion and lists an earlier result separately. Otherwise,
the screen prefers the newest failure among the last 50 runs. If no check
failed, **Open result** shows a recent result instead. A job that stopped
before testing the app is not proof that the app broke.

For a new team with no results, choose **Connect GitHub** if available.
Select the test repository, review and merge the workflow GitHub proposes,
then open the change to test. Return to the original tab to watch for
a result, or go to **Runs**. You don't need to choose
a plan. For other ways to run checks, use the options below the shortcut.

## Record a trial

Use one row per first-time participant. Use the same team size, access
rights, starting repository and broken change on both systems. Start with
clean teams, not a team with earlier results. Alternate which system goes
first. Don't show these instructions to the participant.

1. Time the wait for hosted access separately. Enter the seconds waited so
   far and set `hosted` to null if the person hasn't signed in with access.
2. Start a clock at sign-in. Record `result` when the person sees a check
   of that change with an actual outcome. Don't count examples, a queued
   run, or a setup error. Keep timing until they correctly describe the
   broken action, what happened instead, and point to evidence in the run.
   Enter that time as `explained`. Both times are seconds since sign-in.
   Record any assistance, even a hint. Keep people who stop in the sample.
3. Separately time hands-on work through the first result on each system.
   Include installation, configuration and troubleshooting, not waiting.
   For self-managed setup, start before installation. Use null for an
   unreached result or explanation, or for an entire attempt not started.
4. Keep anonymous observations locally. Don't commit the file. From the
   repository root run `node console/test/setup-times.mjs < trials.json`.

Example input (invented, not measured):

```json
[
  {
    "participant": "A",
    "accessWait": 1200,
    "hosted": { "handsOn": 90, "result": 240, "explained": 320, "helped": false },
    "selfManaged": { "handsOn": 600, "result": 900 }
  }
]
```

The ten-minute goal needs at least ten people with access. At least 80%
must explain the failure without help. The setup comparison uses only
completed pairs: divide the difference in median hands-on seconds by the
self-managed median. The brief asks for 30% less time; the checklist asks
for 95%. Report both with the sample size and unfinished attempts. A null
outcome means there isn't enough information to decide.
