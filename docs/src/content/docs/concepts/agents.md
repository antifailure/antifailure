---
title: Agents
description: What the agent runner does, and why a workflow is described rather than scripted.
sidebar:
  order: 10
---

An agent uses the environment the way a person would: it opens the application
in a browser, signs in as a persona, and works through a workflow described in
prose.

```yaml
personas:
  - name: owner
    email: owner@example.test
    role: admin
    login: password

workflows:
  - name: sign-up
    persona: owner
    description: >
      Sign up for a new account with a fresh email address. Complete every
      required field, submit, and confirm you land on a signed in page rather
      than back on the form with an error. Then confirm a welcome email arrives.
    expect:
      - The account is created and the session is signed in.
      - A welcome message arrives in the inbox.
```

## Why prose and not a script

A selector-based script tests that the page still has the elements it had when
somebody wrote the script. It breaks when a button moves and passes when a
button stops working, which is close to the opposite of what is wanted.

A description says what a person is trying to do. The agent finds its own way,
so a renamed field does not fail the test and a broken flow does.

The cost is honest: it is slower and less deterministic than a selector script.
It is worth it for the flows that matter and wasteful for a unit test.

## What `expect` is for

`description` is what to do. `expect` is what must be true afterwards, and it is
what the verdict is decided against. Without it, an agent that clicked around
and got nowhere can be reported as having finished.

Afterwards is the word to read twice. An expectation is checked against the page
the workflow ends on, so naming something that is only on the page it starts
from asks for a page that cannot exist, and the workflow can never pass however
well it works. A sign-in workflow expects the signed in state, not the button it
pressed to get there.

With no model key, the check is made against the page's visible text. Two
consequences worth knowing before you write one:

- A sentence about your product ("the totals are right") usually shares no word
  with the page, so it can be neither confirmed nor contradicted, and the run
  comes back `unverified` rather than passing. Name what the page says.
- A placeholder is not visible text. `filter by action` inside an empty input is
  what a browser shows and not what it reports, so an expectation naming one
  never matches. Name a heading, a label, or a value instead.

A model key removes both limits, because the model reads the page rather than
matching words against it.

## Budgets

```yaml
    budget:
      steps: 40
      duration: 5m
```

`steps` is the most actions one attempt may take, and `duration` is the time
the whole workflow may take, retries included. A workflow that declares neither
gets 60 steps and ten minutes.

For `duration`, a workflow that reaches it is stopped where it is and ends as
blocked with the budget named, and no further attempt starts. It is stopped mid
step if it is waiting on a page. The result says how far in the budget was
reached, the attempt, and the last thing the agent did:

```
Stopped at its time budget of 5m, 5m into the workflow on attempt 1, after:
Press Pay now: the form is complete.
```

Blocked rather than failed, because an unfinished run is evidence about neither
the change nor the application, so it never counts against a pull request.

For `steps`, a workflow that uses every step passes if everything it expected is
visible on the page it reached, fails if that page answered with an HTTP error,
and otherwise ends as blocked with the step budget named:

```
Stopped at its budget of 40 steps: the page it reached does not show what was
expected.
```

A blocked workflow is never a partial pass.

An agent that cannot find its way will keep trying. The budget is what turns
that into a result instead of a bill, and a workflow that regularly exhausts one
is usually telling you the flow is genuinely hard to complete.

## The runner

The agent runner ships beside the binary and travels with the release, so the
source a release was tested with is the source it runs.

```
AF-AGT-004 Antifailure's runner could not be found: no runner directory beside
the binary.
AF-AGT-001 Antifailure's runner could not be started: node: command not found.
AF-AGT-003 Antifailure's runner returned no output that could be read: exited
with status 1.
```

`af runner check` verifies it can start before you need it, and `af doctor`
includes that check.

Installed is not the same as able to run. `af runner install` finishes by
launching the browser headless and opening a blank page, and says Ready only
when that worked. On a fresh Linux host Chromium often installs and then cannot
start because system libraries are missing; the install then exits non zero,
names the libraries it finds missing, and prints the command that
installs them for the distribution it finds (`sudo npx playwright install-deps
chromium` on Debian and Ubuntu). `af runner check` and `af doctor` run the same
launch, but only for the installed runner or the one shipped with the binary.
When the browser cannot start, `af runner check` exits non zero and says why,
so a runner that cannot drive a browser is never reported as ready.
A runner inside the checkout is code from the checkout, so launching its browser
needs `--probe-checkout-runner`, which you should use only on a checkout you trust.

## The model

A model reads the page and decides what a person would do next. The key is
yours and it stays on your machine. See
[your own model key](/docs/guides/model-keys) for storing one, proving it
works, pointing it at a local model, and what does and does not leave the
machine when it is used.

With no key the deterministic planner runs instead, which is a supported mode
rather than a broken one: workflows still drive a real browser and still
produce a verdict.

## Recording what the model answered

Asking a model is the only part of a run that is not deterministic: the same page can produce a different plan
twice, so a check that asks a model on every pull request is a check that can
change its answer with nothing in the repository changing. That is what makes a
workflow written as a sentence work, and it is also what makes it worth
pinning.

Recording fixes both that and the bill. Point the runner at a directory and
every prompt and answer is written to it, one readable JSON file per exchange.
Every run afterwards reads from that directory, reaches no network, and costs
nothing.

```sh
# Once, with a key set, to make the recording.
AF_MODEL_CASSETTE=.antifailure/cassette AF_MODEL_CASSETTE_MODE=record af test

# Afterwards, and in CI, with no key at all.
AF_MODEL_CASSETTE=.antifailure/cassette af test
```

| Variable | Default | What it does |
| --- | --- | --- |
| `AF_MODEL_CASSETTE` | unset | The directory of recordings. Unset means the model is asked live. |
| `AF_MODEL_CASSETTE_MODE` | `replay` | `record` asks the model and writes what it answers. `replay` reads only. The default is the one that does not spend money on a schedule. |
| `AF_MODEL_PROVIDER` | `anthropic` | Which provider a replay is filed under, when there is no key to read it from. |
| `AF_MODEL` | the provider's default | Which model, likewise. |

A recording is filed under the whole prompt, which already contains the page's
accessibility snapshot, the workflow, and the history. So a page that changed
is a different key, and a replay that finds nothing **refuses**. It does not
fall back to asking the model, and it does not fall back to the deterministic
planner: the workflow is reported `blocked`, which is a statement about the
recording rather than about your application, and the message says to
re-record.

That refusal is the point. A cassette that quietly reached the network would
spend money nightly and nobody would notice; one that quietly degraded to the
deterministic planner would keep passing while the recording rotted.

A cassette stores model prompts, which include page content, in the directory
you choose, so do not commit one for an application with real data.

## What a run spent

When a model reads the pages, `af test` ends with one line saying how many
input and output tokens the run used and in how many calls, and each workflow's
line carries its own total. `af test -o json` has the same figures as `usage`,
on the run and on each workflow, and leaves the field out when no model was
called. A workflow's total covers every attempt, retries included.

Two cases are labeled instead of left to look free. A run replayed from a
cassette says the figures were replayed from a recording and not billed this
run. A call whose answer carried no usage figures, from a provider that left
them out or from a recording made before this existed, counts as a call with
zero tokens and is reported as unreported.

## Independent workflows

```yaml
    independent: true
```

By default workflows share an environment and run in order, because a sign-up
usually has to happen before a subscription. `independent: true` says this one
does not depend on the others, which lets it run at the same time as its
neighbors.

Exactly what runs together:

- A run of workflows in a row that are all `independent: true` runs as a group,
  at most four at once, or fewer on a machine with fewer than four CPUs. Set
  `af test --concurrency 8` or `AF_CONCURRENCY=8` to change the limit. The
  ceiling is 16, and a value that is not a whole number above zero stops the
  run rather than being ignored.
- A workflow that is not independent never runs beside another. It starts when
  everything declared before it has finished, and everything declared after it
  waits for it. So `signup`, then three independent checks, then `billing`
  runs the three checks together and the other two alone, in that order.
- Two workflows that sign in as the same persona never run at the same time,
  even when both are independent, because a sign-in code is looked up by the
  persona's address and two sign-ins at once would take each other's code.
- Each workflow gets its own browser window with its own cookies and storage,
  inside one Chromium process that the whole run shares. Nothing a window
  stores reaches another.
- What `af` cannot separate is your application's own data. Two independent
  workflows run against the same app and the same database, so mark workflows
  independent only when they do not touch the same rows.

Retries, time budgets, the five verdicts, and the video and trace for each
workflow work exactly as they do when it runs alone, and results come back in
the order you declared them. A response a model invented for an outside call
marks every workflow running at that moment as unverified, because the log
cannot say which of them caused it.

Related: [workflows](/docs/guides/workflows), [personas](/docs/guides/personas),
[invariants](/docs/guides/invariants).
