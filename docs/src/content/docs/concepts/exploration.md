---
title: Exploration
description: Agents that pursue a goal with no declared workflow, and report where an application costs somebody effort without failing.
sidebar:
  order: 11
---

A workflow says what to do and what proves it happened. An exploration says
only what somebody is trying to achieve, and then wanders.

It reads each page through the accessibility tree, chooses somewhere to go,
goes there, and writes down every place the application cost it effort. That
answers the question a declared workflow cannot ask: nothing broke, so why
would somebody give up here.

```yaml
explore:
  enabled: true
  goals:
    - name: upgrade-a-plan
      goal: Upgrade the workspace from the free plan to the paid one.
      persona: owner
      seed: upgrade-a-plan
      start_path: /settings/billing
      slow_ms: 3000
      budget:
        steps: 40
```

Run it with `af explore`. Every finding names the page, the control and the
step, so you can go and look.

`af ci` also runs enabled goals, before declared workflows and their final
database invariants, so those invariants observe writes made while exploring.
Its JSON and pull request report retain the observations, page and move counts,
and trace paths. No extra flag or model key is required. Set a step budget on
each goal to bound the work, and a `budget.duration` to bound the time. A goal
that sets no duration stops after ten minutes. A configured goal with no browser evidence makes
the check incomplete, not a clean exploration; observations remain advisory.
That incomplete result takes precedence over warnings and flaky workflows,
but never hides a real workflow, invariant or policy failure.

## An exploration cannot fail your build

`af explore` reports `pass`, or `blocked` when a goal could not be explored, and it
exits zero for both. If it cannot start, for example because no environment is up, it
exits with an error.

Nobody declared what the application should do on the pages an exploration
wanders onto. A run that noticed people would hesitate at a control has not
shown that the change under review broke anything, and turning that into a red
mark would put a failing check on a pull request that is fine. A check like
that gets muted, and a muted check is worse than none, because everybody
believes it is still running.

So findings go in the report body. They never reach the exit code, and
`af test` still decides whether the change is safe.

An exploration that could not open the application, or whose persona could not
sign in, reports `blocked`, the same as a workflow would. Blocked is not a
clean run: it means nobody looked.

An exploration that came to a page the server answered with an error, HTTP 500 or
above, reports `blocked` too and names the page, because nobody could look at what
is behind it. A 502, 503 or 504 counts only when the page answers with an error again
two seconds later. What it found on the other pages is kept.

## Reproducible from the seed

Every choice an exploration makes comes from its seed. The same seed against an
application that answers the same way takes the same path, step for step.

Times are measured on the machine's own clock, so they change from run to run.
A `slow_response` finding can appear in one run and not in the next, and a run
that reaches its time limit can stop at a different step.

Each result carries the command that replays it:

```
af explore --only upgrade-a-plan --seed upgrade-a-plan
```

The seed defaults to the goal's name, so a manifest that sets nothing still
replays. Two goals may not share a seed: they would walk the same tie breaks
and cover less than their step counts suggest.

One consequence is worth stating. The values an exploration types into a form
come from the seed too, so replaying a sign up types the same address as the
first run, and an application is right to refuse it. Fresh data and a path
that repeats cannot both come from one seed, and the path that repeats is what
an exploration is for.

## Pointing an exploration somewhere else

The goal in the manifest is the default. Five flags point it somewhere else for
one run and write nothing to disk, so the same goal can be explored as a less
privileged persona, from the page in question, on a phone:

```
af explore --only upgrade-a-plan --persona viewer --start /settings/billing --viewport phone
```

| Flag | What it changes |
| --- | --- |
| `--persona` | Explores as a persona the manifest declares, instead of the goal's. A name the manifest does not declare is refused with AF-AGT-022, and the refusal lists the ones it does. |
| `--start` | Begins on this path instead of the goal's `start_path`. It is a path on the running environment, beginning with a single `/`. A URL is refused, because the environment under test is the only place an exploration may go. |
| `--viewport` | `phone` is 390 by 844 with a touch screen and a phone's user agent, `tablet` is 768 by 1024, `desktop` is 1440 by 900, and `WIDTHxHEIGHT` is any size from 320 to 3840 a side. Without it the runner opens 1280 by 800. |
| `--budget` | A bare number such as `8` replaces the goal's step count, and a duration such as `5m` replaces its `budget.duration`. Each leaves the other alone, and the run stops at whichever runs out first. |
| `--focus` | A sentence whose words decide which control is pressed first. It never changes the goal or what counts as reaching it, so it cannot make a run pass. |

A phone is more than a narrow window. A layout that switches on a media query
reflows for the size alone, but one that switches on touch or on the user agent
does not, and a narrow desktop window would report the desktop layout as the
phone's. So `phone` changes all three.

A value that is not one of these is refused with AF-AGT-023 before the manifest
is read or the environment is asked anything.

Each result says how it was pointed, on the line under the goal's name:

```
as viewer from /settings/billing on phone 390x844
```

The JSON carries the same three facts as `persona`, `startPath` and `viewport`,
reported by the runner as it actually ran rather than copied from the flags.
The replay line carries the flags too, quoted for a shell, because a finding
made on a phone and replayed in a desktop window walks somewhere else. A
workflow emitted from a run on a phone says in its notes that a declared
workflow runs in the default window.

The `explore_for_friction` tool takes the same five as `persona`,
`start_path`, `viewport`, `budget` and `focus`.

## What it will not press

An exploration signs in as a real persona with real permissions on a real
branch. An agent that presses "Delete workspace" on step three has removed
what every later step would have looked at, and one that signs out turns every
page after it into the logged out one.

Controls whose accessible name reads as destructive are refused: sign out, log
out, delete, remove, revoke, and cancelling an account, subscription, plan or
workspace. "Cancel" on its own can be pressed, because it usually closes a
dialog. A control that cancels something else, or refunds, transfers or
withdraws it, is refused unless the goal says so. What the goal says not to do,
as in "do not pay", is refused too.

Each refusal is listed, so an unexplored corner reads as unexplored rather
than as clean.

## It stays inside the application

The application is the host an exploration was pointed at, the names under that
host, and its other services when the environment runs on this machine. When a
link, a form or a redirect leads anywhere else, the exploration goes back. It
does not read, type into or press anything there, and it lists the site the link
leads to.

The [egress rules](/docs/concepts/egress) decide whether the other site is
contacted at all. Without a rule for it, the request is refused before it
arrives. A sign in on another site needs a rule for that site, and without one
the exploration is `blocked` and names the rule to add.

A page that did not get a script, a style or data from another site is listed as
not judged, because it may not work without it. A script that only measures
visits does not count.

## The taxonomy

Seven kinds. Every one is decided from something the runner measured, which is
why there is no "confusion" and no "frustration" here: the runner can see a
control that did nothing and steps that lead round in a circle, and it cannot
see a person's patience.

| Kind | What it means |
| --- | --- |
| `no_effect` | A control was activated and nothing changed: same address, same controls, same fields, same text. |
| `dead_end` | A page offers no way onward at all: no control and no field, or nothing but controls an exploration must not press. Not a page whose controls this run happens to have tried already, which is just the run finishing. |
| `revisit` | Steps that should lead forward, such as submitting a form or pressing Continue, go round in a circle. A menu link back to an earlier page is not a loop. |
| `unnamed_control` | The page carries interactive elements with no accessible name, so neither a screen reader nor an agent can say what they do. |
| `slow_response` | One step took longer than `slow_ms` allows. The reading and the threshold are both on the finding. |
| `unpressable_control` | A control could not be pressed because another element covered it or the page would not let it be reached. It names the control and, when Playwright says so, what covers it. |
| `server_error` | A page was answered with an error of the server, HTTP 500 or above, whatever the page shows. It names the control that led there. |
| `goal_unreached` | The goal could not be reached: the control it names is broken, or everything was explored and no page mentions it. When neither is true, the goal is listed as not judged, with its missing words. |

Each finding carries the page, the control where one element is responsible,
the step, a confidence, what happened and what to do about it. Confidence is
`high` when the runner measured it and `medium` when it inferred it from the
goal's words.

There is deliberately no severity score and no estimate of lost conversions. A
number with no measurement behind it reads as evidence and is not.

## Turning a discovery into a workflow

The report is not the valuable part. The valuable part is that a run which
found something becomes a check that runs on every pull request.

```
af explore --only upgrade-a-plan --emit-workflow
```

That prints the `workflows:` block which replays the path, built from the moves
the agent actually made, with the accessible names it used. Paste it into
`antifailure.yaml` and `af test` runs it from then on.

Two things about the emitted block are said out loud rather than hidden. Its
expectation is the goal sentence, because an exploration knows what it was
looking for and not what a passing page should say: check the words appear on
the page the run ended on, or rewrite it. And a friction finding is not an
expectation. "Pressing Upgrade plan changes nothing" is something to fix, not
an outcome to assert, so the emitted workflow will not carry it. The notes
printed alongside name every finding it leaves behind.

## What it types, and what it prints

An exploration fills a form with the same values a declared workflow uses: a
reserved `example.test` address, the `+1 555 0100` block, and Stripe's test
card. Nothing it types can reach a real inbox, handset or processor.

A form submitted with GET puts every field in the address bar, and that address
travels into a finding and into a pull request comment. So anything the agent
typed is removed from every URL it reports. The URL keeps its path and the names of
its parameters, without their values. A part of the path that the agent typed becomes
`:token`.

## Evidence

An exploration captures what a workflow captures: a video, a Playwright trace,
a screenshot, the browser console, and the requests the page could not make.
The trace is the thing to open.

Those files live in the run's artifacts directory. On a CI runner that
directory does not outlive the job, so treat a trace path in a report as
something to open while the run is fresh rather than as a durable record.

## What this does not do

It drives one browser, one context, one page, in a serial loop. There are no
parallel tabs and no shared session between them.

It does not model personality. Timing and choice come from the seed and the
goal's words, not from a trait vector, so an exploration is not a claim about
how any particular kind of person behaves.

It chooses without a model. `af test` will read a page with a model when you
set a key; `af explore` never does, because a model's answer is not
reproducible from a seed and reproducibility is the property this feature
exists to have.

## See also

- [Agents](/docs/concepts/agents), for declared workflows and the verdicts
- [Workflows](/docs/guides/workflows), for writing the block an exploration compiles into
