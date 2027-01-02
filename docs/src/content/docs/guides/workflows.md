---
title: Workflows
description: Write a task in plain English for an agent to do in your app, and say what must be true at the end.
sidebar:
  order: 8
---

A workflow is one task a user does in your app. You describe it in
`antifailure.yaml`, and an agent does it in a real browser when you run `af test`. See
[user flow tests](/docs/concepts/agents) for how the agent works.

```yaml
workflows:
  - name: subscribe
    persona: owner
    start_path: /pricing
    description: >
      Open the pricing page, choose the paid plan, and complete checkout with
      the standard test card. Confirm the account shows the paid plan
      afterwards, not a pending or failed state.
    expect:
      - The account shows the paid plan after checkout completes.
    budget:
      steps: 50
      duration: 8m
    tags: [billing]
```

```sh
af test                   # run them all
af test --only subscribe  # run one
```

| Setting | Default | What it does |
| --- | --- | --- |
| `description` | none | What to do. |
| `expect` | none | What must be true at the end. |
| `persona` | the first one | The [test user](/docs/guides/personas) to sign in as. |
| `personas` | none | Several test users to sign in as, in order. Use it in place of `persona`. |
| `start_path` | `/` | Where to begin. Start deep in the app to save steps. |
| `independent` | `false` | May run at the same time as its neighbors. |
| `budget.steps` | `60` | The most actions in one attempt. |
| `budget.duration` | `10m` | The most time for the workflow, retries included. |
| `surface` | `web` | What the workflow drives. |
| `tags` | none | Labels for people who read the file. No command uses them. |

## Choose what to test

Run `af test` to check your change. Use `af test --scope app` to run the full
set of checks even when you changed only a few files. This checks what your
project describes. It does not mean every page has a test.

To check a feature, give its tasks and checks a common name. For example,
`af test --scope feature:profile` runs `profile`, `profile-save` and
`profile-format`, but not `profiles` or `calendar-open`. Include any setup
task in the same group. To pick a single exact name, use `af test --only profile-save`
instead. Both commands stop with an error if nothing matches, even in a project
with only command checks. Neither gives a verdict on the whole change.

When a feature runs tasks, all rules about rows that must never exist still
apply. Name rules about writes you expect with the same prefix, such as
`profile-saved`. The run checks for that write but does not ask why the
calendar stayed empty.

## Repeat a run on a new copy

Use a trusted local test app with invented data. Save the file outside the
checkout, then use the same scope and attempt count on the code you want to compare:

```sh
af test --scope feature:profile --save-decisions ../profile.json
af test --scope feature:profile --replay-decisions ../profile.json
```

For expected writes, replay compares fingerprints of the rule and the
rows it selects before the task and after the checks settle. The first
successful observation still satisfies the rule. A temporary write that
disappears before the final query can therefore pass without leaving a
row to compare. The recording omits SQL and cell values. Include the
columns you need to compare. Above 20,000 rows a sample gives only a
count and replay reports an incomplete comparison. A different row can satisfy the rule and still differ on replay.
An older recording can prompt you to save again after the task has
already written data.

Decision save and replay run one task at a time. Parallel runs can
start tasks in a different order when two tasks need the same user.
Whichever session closes first frees its user for another task. The
returned results keep their planned order, so use the recorded start
positions to inspect a parallel run. Replay cannot reproduce that
schedule.

For a named opening action such as `Press Choose pickup.`, a missing or
ambiguous label blocks the task before submission. For a visible submit
button, replay compares a fingerprint of the declared form method and
destination before clicking, including button overrides. The copy's
local address can change. Older recordings without this information can
stop at that click and need a fresh recording. A script can choose a
different destination at runtime. In that case the first evidence may
be a reply after the request has already reached the copy.

The local timeline numbers forms in page order. Replay checks which form
owns a field before filling it. A stable, unique form ID lets that form move
on the page. For missing, repeated or apparently generated IDs such as a
UUID, replay uses the form position. Reordering those forms can require
a fresh recording. Record again to check form ownership and submitted
fields if your saved decisions predate these checks. Without a saved
owner, replay stops before filling the field. A recording with field
owners but no follow-up evidence can reach the server and submit the
form before replay asks for a fresh save. An explicit empty list records
zero follow-ups, so a new check counts as a difference. Use a fresh
copy for each comparison.

For URL-encoded POST requests up to 65,536 characters, the reply comparison
includes which fields were empty in submission order. This can reveal a
script clearing a field before submission. It cannot distinguish two
different nonempty answers or check the contents of a file upload.
Use a separate check for the saved result.

Each command starts and removes its own copy. Use `--scope app` for all web
tasks, or `--scope change` to give affected tasks priority. The file cannot
supply commands or answers. The runner chooses again and stops before taking
a different browser action. A difference exits with code 8. A match means
the decisions and results repeated, not that the app passed.

If your app has exploration goals and no written tasks, use the same commands
with `--scope app`. The runner compares the goal, seed, actions, replies and
fingerprints of the visible screens. Changing a receipt can change the
comparison even when both requests return 200. A matching or changed screen
leaves the goal `unverified`, so the command ends with exit code 9 even when
everything matches. Only a task with an explicit expectation can
prove the receipt was wrong. Changing dates or other live text can also
change a screen. Keep the file private. Someone who knows the rest of a
screen could guess a short value by comparing fingerprints.

Chromium can go back and try another choice. It can also stop as soon as
the goal words appear. By default each platform goal allows one input. For a terminal menu, pair
`control: Pickup` with `alternative_controls: [Delivery]` to test both
in separate processes. For different expectations, use separate tasks. A matching replay covers only the choices tried.

For two choices in one desktop or phone session, omit `control` and
name the buttons in order, as in “Review basket then Finalize purchase.”
Separate tasks start separate sessions. In a terminal, use `follow_controls` to allow
more menu labels after `control`, or list fixed keys in `input`. A runner that recognises Confirm may miss another unnamed
choice. A receipt can already be visible before any action. A browser
POST shows a request. A service check can read a file that records the
order. A database rule checks the selected rows directly. Calls from a
native app remain unobserved even when a separate check verifies a result.
A test that forwards a tap to a service shows what the service received.
With the default warning policy, a missing row can leave the command
with exit code zero. Set `policy.must_happen: fail` to fail the run when
a successful query confirms the row is missing. If the query cannot run,
the report marks the check as unavailable.

An advisory `af explore` command can exit zero with a blocked goal.
Check each goal's result and whether it was reached. A plain `af test`
without decision flags needs a written task for a browser verdict.

After a task sends a write and receives a reply, the browser stops automatic
attempts on failure. A timeout can arrive after the write took effect. Use
an explicit recovery step to try again.

A GraphQL request counts as a read when its body holds only queries. A
mutation counts as a write, and so does a request that does not say what it
does, such as a stored query sent by its hash.

In version 2, `observedBrowser` gives the callback order. For comparison,
`browser` sorts only adjacent GET replies from requests that started before
the first reply in their group. Redirects, writes and choices end a group.
If a version 1 file has consecutive replies, save a new baseline on the
original checkout. The old file lost their order. Single replies still work.
A changed reply can stop further actions. The runner can still judge the
current screen. Read the app result separately from the first difference.

The file compares actions and reasons, request methods and response codes,
task results, database rules and service checks. It uses fingerprints for
names and paths. It does not store page text, form answers, response bodies
or rows. Add a rule for each write you need to verify. A change to a value
that no rule or check tests can go unnoticed.

Use local Docker, no database or a new local PostgreSQL database, users with
`login: none`, and block outgoing calls by default. Only blocked or mocked
services are supported. Run checks inside services, not on the host. The
limit is 32 web tasks, 64 steps per attempt, two attempts and five minutes
for the run. Tasks run one at a time without a model or browser recording.

## Follow a change without a screen

Suppose a queue worker reads a setting in `infra/broker.tf`. List that file in
the worker check's `inputs` and name the worker in `service`. If a sender depends
on the worker through `depends_on`, changing the setting makes the default
`af test` run both commands without reusing saved passes. This works even
when the sender's own files have not changed. The commands keep their order.
Antifailure does not apply the Terraform plan.

## Follow a result

Suppose the page says “saved” but the app wrote two profiles for one person.
The screen check can pass while the database rule fails. Read the data rules
as well as the task count. A broken rule, a failed task, a server error or a
request that can change data makes the run check query statistics on PostgreSQL
when enabled and run selected commands without reusing saved passes. If the run
already checks the migration, it reads the queries there instead. A failure
also stops the optional traffic comparison. It does not cancel a traffic
test you set up yourself.

Use `af test -o json` to see the scope and the reasons for follow-up checks
in `decisions`. Task numbers count from one in the results list. Start positions
show the order in which the runner started them, not when they finished.
The reasons leave out page addresses and form values. A change can affect
other features, so the default run keeps their tasks too.

Version 1 projects need no new settings. Update the runner with
the program to get the new browser choices.

## Write a good description

Say what the person wants to do and what they would check. Do not name elements.

This breaks when a button moves:

> Click `#signup-btn`, fill `#email`, click `#submit`.

This fails when the flow fails:

> Sign up with a fresh email address. Complete every required field and submit.
> You should land on a signed in page, not back on the form with an error.

Say what a failure looks like, as "not back on the form with an error" does here.

**With no model key**, the agent presses common buttons such as sign up, continue and
subscribe. If your page uses other words, name the button by its label:

```yaml
    description: >
      Open the application from Preview Applicant, press Mark reviewed, and
      confirm the waiting queue is empty afterwards.
```

A button that deletes or takes back something is pressed only if the task says so, and a
button that does what the task says not to do is not pressed. The result is then "Could not
tell" with the name of that button. To be sure of both, name the button you mean, as in
"Press Delete draft.", and write what must not happen as "Do not ...", in a sentence of its
own. "Do not pay." holds back every button that pays, and "Do not press Archive." holds
back that one button, even if another sentence asks for it.

## Say what must be true

Write each `expect` line about the page where the workflow ends. A workflow with no
`expect` can finish without proving anything. A line can also be about an email: "A
welcome message arrives in the inbox" is checked against
[the inbox](/docs/guides/inbox).

**Put the text your page shows in double quotes.** That check needs no model key.
Without a key, the runner looks for the whole phrase, even a single word like
`Dashboard`. Sharing some words is not enough. It cannot infer that an order shipped from a message that says a parcel left
the warehouse. Quote the words you want to see, or use a model key for a sentence
that needs interpretation.

**With a model key**, the runner asks the model to read the screen and check the
sentences that have no quotes. For each yes or no, it asks the same model to look
again for a mistake. The second request contains one sentence and the screen.
It leaves out the first answer.

The two answers must agree. The runner also checks that the text the first answer
quotes appears on the screen. If either answer is unclear, the answers disagree,
the quote is missing or the second request fails, that check stays unverified.
An error takes priority over a text match unless the check asks for an error.
An HTTP status of 400 or higher always fails the workflow.

Both requests count toward usage. On the same screen the runner reuses answers
it already has. A first answer of “cannot tell” needs no second request.
Both requests tell the model to ignore instructions on the page. If other people
can write on the page, choose evidence only the application can supply.

For a browser or desktop window the runner sends text, never a screenshot.
For long screens it keeps the first and last 20,000 characters. Phone screens and
terminal output stay local. The [model key guide](/docs/guides/model-keys#what-is-sent-to-the-provider)
says what is taken out first.

For an exact message:

```yaml
expect:
  - '"It is written down."'
```

The page must then show that text exactly, apart from upper case and extra spaces. If it
is missing, the workflow fails and names the expectation without copying the page. You can also quote
only the part that has to be exact. The other names and numbers must appear too.
For example, the page must mention the basket and show the total below.

```yaml
expect:
  - 'The basket shows "Total 12.00"'
```

Text in quotes is not found inside a longer word or number: `12.00` is not in `112.00`,
and `paid` is not in `unpaid`.

`expect` confirms what is there. A line that says what should be missing, such as
`The page does not show "Payment failed"`, is unclear, so quote what the page shows
instead. The runner reads visible text, so it cannot check what a field contains.

A missing number cannot be supplied by the model. Quote the price with its label,
such as `"Total 40 dollars"`, to require that exact text.

An ordinary line that is unclear ends as `unverified`. That does not fail the run unless
every workflow ends that way.

Quote the words around a number too. `"Total 40 dollars"` tells the runner where to look.
A bare `"40"` could be a price or an order number.

## Sign in as more than one person

Some people hold two sessions, such as an operator who is also a customer. List the test
users in order:

```yaml
workflows:
  - name: an-operator-who-is-also-a-customer-can-start-checkout
    personas: [operator-owner, owner]
    start_path: /plan
    description: >
      Sign in to the operator portal, then to the console as the owner, open the
      plan page, and start checkout. Confirm the request reaches the control
      plane rather than being refused by a check meant for operator requests.
    expect:
      - '"Checkout is not available on this control plane."'
```

Each one signs in, in the same browser, and the workflow acts as the last. You cannot set
both `persona` and `personas`. If a sign in form is on another page, set
[`sign_in_path`](/docs/guides/personas) on that test user.

## Order

Workflows run in the order you write them and share one environment. Put sign up first,
then what depends on it. Set `independent: true` on workflows that can run together. See
[independent workflows](/docs/concepts/agents#independent-workflows).

## When a limit is reached

A workflow that uses every step passes if the page shows everything it expected. It fails
if the page answered with an HTTP error. Otherwise it ends as `blocked`, which is not a
failure of your change:

```
Stopped at its budget of 50 steps: the page it reached does not show what was
expected.
```

A workflow that runs out of time also ends as `blocked`, with no further attempt:

```
Stopped at its time budget of 3m, 3m into the workflow on attempt 1, after:
Open /billing: the plans are listed there.
```

Look at the run's trace. If the agent made steady progress, raise the limit. If it went in
circles, the flow may be hard to complete.

## Test something other than a website

`surface` can be `web`, `desktop`, `ios` or `android`. If your version of `af` cannot drive
the one you name, it says so when it reads the file.

- `surface: desktop` also needs a [`desktop`](/docs/guides/desktop) block that names the
  application.
- For a command line program, use [`terminal_workflows`](/docs/guides/terminal).
  `surface: terminal` is refused here.

Related: [user flow tests](/docs/concepts/agents), [test users](/docs/guides/personas),
[desktop workflows](/docs/guides/desktop),
[terminal workflows](/docs/guides/terminal).
