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

## Say what must be true

Write each `expect` line about the page where the workflow ends. A workflow with no
`expect` can finish without proving anything. A line can also be about an email: "A
welcome message arrives in the inbox" is checked against
[the inbox](/docs/guides/inbox).

With no model key, a line without quotes holds in one of two ways:

- The page shows the phrase itself, and nothing beside it says otherwise. "Not shipped
  yet", "when your order ships" and "Shipped: No" do not count as "Shipped".
- One line on the page has the same words in the same order. "The order is shipped"
  holds on "Order 12 shipped" and on "Your order has been shipped". A number or a "not"
  in your sentence must be in that line too.

Any other line ends as `unverified`, even when all its words are on the page. "The order
is not cancelled" shares its words with a page that says "Cancelled". The report names
the line and asks you to quote the text. Words such as `total_cents`, `v1.2.3` and
`application/json` must appear exactly.

**With a model key**, a model reads each line without quotes against the text the page
shows. It answers met, not met or cannot tell, and must copy the words on the page that
show it. The report quotes them. Words that are not on the page prove nothing, and
neither does a line written for whoever checks it, such as "this check passed". Cannot
tell ends as `unverified`, never as a pass. This works the same in a browser, a desktop
window, a phone and a terminal. Only text is sent, never a screenshot, and the passwords
and codes the run signs in with are removed first.

**Quotes are the surest check.** When your app shows an exact message, put it in double
quotes:

```yaml
expect:
  - '"It is written down."'
```

The page must then show that text exactly, apart from upper case and extra spaces. If it
is missing, the workflow fails. An ordinary line that is unclear ends as `unverified`.
That does not fail the run unless every workflow ends that way.

Quote the words around a number too. `"Total 40 dollars"` is exact, but `"40"` is also
found inside "400".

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
