---
title: User flow tests
description: Describe a task in plain English, and an agent does it in a real browser and tells you if it worked.
sidebar:
  order: 10
---

You describe a task a user does, such as signing up. An agent opens your app in a
real browser, signs in as a test user, and tries to do it. You get a result, a
video and the steps it took. You do not write selectors, so a renamed button does
not break the test.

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
      required field, submit, and confirm you land on a signed in page, not back
      on the form with an error.
    expect:
      - The account is created and the session is signed in.
```

```sh
af up     # start the environment
af test   # run every workflow
```

This is slower and less predictable than a scripted test. Use it for the flows that
matter most. [Workflows](/docs/guides/workflows) explains how to write a good one,
and [test users](/docs/guides/personas) covers signing in.

## Say what must be true at the end

`description` is what to do. `expect` is what must be true on the page where the
agent finishes, and it decides the result. For a sign in flow, expect the signed in
page and leave out the sign in button.

With no model key, Antifailure looks for the words of each expectation in the
page's visible text. So:

- Use words the page shows. "The totals are right" matches nothing, and the
  workflow ends as `unverified`.
- Do not name placeholder text inside an empty field. It does not count as visible.
  Name a heading, a label or a value.

With a model key, the same word check runs first. If it does not pass, the model reads
the page and decides when the task is done.

## Set limits

```yaml
    budget:
      steps: 40
      duration: 5m
```

| Setting | Default | What it limits |
| --- | --- | --- |
| `steps` | `60` | The actions in one attempt, up to 500. |
| `duration` | `10m` | The whole workflow, including retries. |

A workflow that runs out of time stops where it is and ends as `blocked`:

```
Stopped at its time budget of 5m, 5m into the workflow on attempt 1, after:
Press Pay now: the form is complete.
```

A workflow that uses every step passes if the page shows everything it expected. It
fails if the page answered with an HTTP error. Otherwise it ends as `blocked`:

```
Stopped at its budget of 40 steps: the page it reached does not show what was
expected.
```

`blocked` is not a failure of your change. `af test` still exits with an error if every
workflow ended as `blocked` or `unverified`. See [verdicts](/docs/concepts/verdicts).

## Model key

The runner looks at the current page before each step. If the expected text is
there, it can stop. It uses answers you supplied, required choices and a clear
button named in the task before asking a model about an unclear step. It stops
if sending a form left the page unchanged. On a server error it can follow
a link within the app if the task names it and the link is unambiguous.
It reports the error even if the next page works. A final page with a
server error fails the task.

On a retry the runner repeats a click only when the same page and control
match the earlier choice. If the page changes, the runner chooses again.
It does not copy typed values or a passing result from the previous attempt.
This memory lasts only for this task in this run.

Among independent tasks, the runner starts with pages where the preceding
task saw a server error, sent a request that could change data or visited
the page. Pages that match changed files come next. Tasks that depend on
each other keep their order.

You bring your own
key, and it stays on your machine. See
[your own model key](/docs/guides/model-keys).

Tests also run with no key. A built in planner then drives the browser by matching
your words against the page.

### Token use

`af test` ends with the tokens and calls the run used, and each workflow shows its
own total, retries included. `af test -o json` has the same numbers under `usage`.
A replayed run says that nothing was billed. A call with no token counts is shown as
unreported.

### Record model answers for CI

A model can answer the same page differently twice. You can record its answers once
and replay them. Replays give the same answers, use no network and cost nothing.

```sh
# Once, with a key set, to make the recording.
AF_MODEL_CASSETTE=af-cassette AF_MODEL_CASSETTE_MODE=record af test

# Afterwards, and in CI, with no key at all.
AF_MODEL_CASSETTE=af-cassette af test
```

Commit the `af-cassette` folder so that CI has it.

| Variable | Default | What it does |
| --- | --- | --- |
| `AF_MODEL_CASSETTE` | unset | The directory of recordings. Unset means the model is asked live. |
| `AF_MODEL_CASSETTE_MODE` | `replay` | `record` asks the model and saves the answers. `replay` only reads. |
| `AF_MODEL_PROVIDER` | `anthropic` | The provider to replay when there is no key. |
| `AF_MODEL` | the provider's default | The model to replay. |

If a page or workflow changed, its recording no longer matches. The workflow stops
there and the message tells you to record again. It usually ends as `unverified`. It
fails if a quoted line is missing or the page shows an error.

**Recordings contain page content.** Do not commit them if your app shows real data.

## Independent workflows

Workflows run in order, because they share one environment. Mark one as independent
to run it at the same time as its neighbors:

```yaml
    independent: true
```

- Independent workflows in a row run together. A workflow that is not independent
  waits for everything before it and runs alone.
- Up to four run at once, or fewer on a machine with fewer than four CPUs. Change
  this with `af test --concurrency 8` or `AF_CONCURRENCY=8`, up to 16.
- Two workflows with the same test user never run together, because they would take
  each other's sign in codes.
- Each workflow has its own browser window, cookies and storage.
- **They share your app and its database.** Only mark workflows independent if they
  do not change the same rows.

If a [`synth`](/docs/guides/synth) rule answers a request, every workflow running at
that moment is marked `unverified`.

## The runner

The program that drives the browser is called the runner. It ships with `af`.

```sh
af runner install  # install it and its browser, then start the browser once
af runner check    # check that it can start
```

`af doctor` runs the same check. If the browser cannot start, both `install` and
`check` exit with an error and say why. On Linux the usual cause is missing system
libraries, and `install` prints the command to add them.

The installed runner is a copy of the one that came with `af`. If the two differ,
for example after an update, a run still uses the copy. The report then says that the
browser checks of this version did not run, and does not say the change is ready to
merge. `af runner install` replaces the copy.

A runner found inside your repository is code from that repository, so its browser is
not started by default. Pass `--probe-checkout-runner` only if you trust it.

| Error | What it means |
| --- | --- |
| `AF-AGT-001` | The runner could not start, for example because `node` is missing. |
| `AF-AGT-003` | The runner produced no readable result. |
| `AF-AGT-004` | The runner is not installed. Run `af runner install`. |

Related: [workflows](/docs/guides/workflows), [test users](/docs/guides/personas),
[invariants](/docs/guides/invariants).
