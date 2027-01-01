---
title: Invariants
description: Statements about your data that must be true while agents use the application, and after.
sidebar:
  order: 11
---

An invariant is a read only query that must return no rows. It is asked of the
environment's own database while the workflows run and again after them, so a
flow that looks fine on the screen and damages the data is caught by the data.

```yaml
invariants:
  - name: no-orphan-orders
    description: Every order belongs to a user that exists.
    sql: |
      SELECT o.id FROM orders o
      LEFT JOIN users u ON u.id = o.user_id
      WHERE u.id IS NULL

  - name: no-negative-balances
    description: A balance can be zero and never less.
    sql: SELECT id FROM accounts WHERE balance < 0
```

Rows returned means the invariant is violated, and the rows are the evidence.
`af` prints them on your own machine. In CI and in the pull request comment you
get their number. A `bytea` value is shown as its length.

## When each one is asked

In `af test` and in `af ci`, against the environment's own branch:

| Invariant | Before the workflows | During them | After them |
| --- | --- | --- | --- |
| with nothing added | no | a few times a second | once |
| with `always: true` | no | a few times a second | once |
| with `timeout` | no | no | until it holds or the time runs out |
| with `must_happen: true` | once | a few times a second, until it happened | once, or until the `timeout` |

"During" is the time in which the workflows run, and nothing else. Exploration
and the inspection of the interface are outside it.

The asking during the workflows takes one more connection to the database, read
only, and stays small. After each statement the engine waits at least four times
as long as it took. A statement that did not finish in 2 seconds gets more time
at its next ask, and is asked less often for it. While it runs, an `ALTER TABLE`
in your application can wait for it, for up to 2 seconds in the usual case.

While load runs, with `load.during_agents`, everything is asked about once a
second, and the asking keeps to a tenth of one connection, so that it does not
change what the load measures.

`af chaos` asks the invariants before and after each fault, and leaves the ones
with `must_happen` out.

## A break that heals

A balance goes below zero, and three seconds later the application corrects it.
Asked once at the end, the rule holds. Asked during the workflows, the break is
seen, and the run says so:

```
  invariants
  warn  no-negative-balances         broken from 09:00:03 to 09:00:06 UTC (3s) while the workflows ran, and holds now
      A balance can be zero and never less.
      | id
      | 7
```

On your own machine, `af ci` and `af test` show the rows, and `af ci -o json`
writes them to its error stream. [In CI](#what-ci-prints) you get the times and a
count. Text from the database stands behind a `|`, so that no row can pass for an
instruction to the CI system.

This is a warning and not a failure, because a correct application can break a
rule for a moment. It may write an order in one transaction and its lines in the
next. For the same reason a break of less than about two seconds is not
mentioned. It is counted for each row, and the first column tells one row from
another, so select the id first. What the warning does to the check is
`policy.invariant_healed`.

If the data may never look like that, say so:

```yaml
invariants:
  - name: no-negative-balances
    description: A balance can be zero and never less.
    sql: SELECT id FROM accounts WHERE balance < 0
    always: true
```

Now one sighting fails the run. A break that starts and ends between two rounds
is still not seen, so `always` is not a proof. A constraint in the database is.

When the database gave no answer to such an invariant for more than 10 seconds,
or never while the workflows ran, the run says so, and `policy.unevaluated`
decides what that does to the check. When it was only slow, the report says how
often it was asked. In a run without workflows there is nothing to watch, and
the answer at the end counts.

These statements are left out of the query report. On a hosted database, where
Antifailure is no superuser, Postgres still counts them in its table statistics,
so a table that only a rule reads can be listed as read end to end.

## Something that must have happened

A run that never refunded an order says nothing about refunds, and passes. Add
`must_happen: true` and the statement selects what the run should have done:

```yaml
invariants:
  - name: an-order-was-refunded
    description: The refund workflow refunds one order.
    sql: SELECT id FROM orders WHERE status = 'refunded'
    must_happen: true
```

It is met by a row that was not there before the workflows started. The
environment starts from a copy of your data, and a refund in that copy is not
one that this run made. When no new row appeared, the run says that it never did
it:

```
  must happen
  warn  an-order-was-refunded        this run never did it; 4 rows were there before it started
      The refund workflow refunds one order.
```

That is a warning. It tells you how far the run got, and not that the change
broke something. `policy.must_happen` turns it into a failure or switches it off.

Add `timeout` when a worker does it after the workflows have returned. A run
narrowed with `--only` does not judge it. `af invariants` has no run to judge
either, so it only says whether such a row is there now.

## On their own

`af invariants` asks them on their own, which is what you want while writing
one, after a migration, or when a run failed and you want to know whether the
data is the reason.

```
$ af invariants

  invariants
  fail  no-orphaned-orders           does not hold
      Every order belongs to a customer that exists.
      | order_id  customer_id
      | 5  999999
      | 6  999998

  0 held, 1 violated, 0 could not be checked
```

A violated invariant fails the run, and the pull request comment says so on its
first line rather than reporting that every workflow passed. The comment
gives a count or a lower bound. To see the rows, check out that commit and
run `af ci` locally. To save the result in a private file, run
`af ci -o json > local.json`. A new run may return different rows.

With no rules, `af invariants` says there is nothing to check. Its JSON
includes a reason in `skipped` and sets `held` to false.

## What CI prints

In CI, `af invariants`, `af test`, `af ci` and `af chaos` report rule names,
results and counts. They leave out the descriptions, column names, rows
and database messages. The report files always use that limit. In CI,
`af explain` also leaves out the statements and descriptions. Support
bundles omit them even on a local machine.

The engine treats any nonempty value of `CI` except `0` and `false` as
CI. A nonempty value of any of the following also counts, even when
`CI` is unset or false.

- `GITHUB_ACTIONS`, `GITLAB_CI`, `BUILDKITE`, `CIRCLECI`
- `TF_BUILD`, `JENKINS_URL`, `TEAMCITY_VERSION`, `BITBUCKET_BUILD_NUMBER`
- `APPVEYOR`, `DRONE`, `CODEBUILD_BUILD_ID`

## Waiting for a background worker

Some data changes after the workflows return. A web request can enqueue a job
that a worker picks up a moment later, so a check made the instant the workflows
finish can see the job still waiting and report a correct system as broken. Add
`timeout` to make the invariant eventual, and the statement is asked again until
it holds or the time runs out:

```yaml
invariants:
  - name: every-job-finishes
    description: Every queued job has a result within a minute.
    sql: SELECT id, status FROM jobs WHERE status <> 'done'
    wait: 1s
    timeout: 60s
```

Without `timeout` the invariant is asked during the workflows and once after
them. With it, it is asked only after them:

- The statement is asked first. If it returns no rows, the invariant holds and
  the run moves on.
- If it still returns rows, it is asked again after `wait`. The default `wait`
  is `1s`, the shortest allowed is `100ms`, and it must be shorter than
  `timeout`.
- Polling stops as soon as a check returns no rows. The last check is always
  made at the `timeout`, so a row that appears just in time is seen.
- `timeout` is measured from the first check, and it can be at most `30m`.

A SQL error ends the wait at once, and that error is the invariant's failure.
The one exception is a lost or refused connection, or a database that is
restarting (SQLSTATE classes `08`, `57P01` and `57P03`). Those are retried until
the timeout, so a database that restarts mid-wait does not make a true invariant
look broken. A statement that runs past its own limit (AF-AGT-010) and a write
attempt (AF-AGT-011) are never retried.

Cancelling the run stops the polling. The invariant is reported as not run to
completion. It is never reported as violated, because nothing was shown to be
wrong.

The local terminal says what happened. A worker that finishes in time reads:

```
  invariants
  ok    every-job-finishes           held after 3 checks in 2.4s
```

A worker that is not running reads:

```
  invariants
  fail  every-job-finishes           does not hold after 60s (61 checks)
      Every queued job has a result within a minute.
      | id  status
      | 17  queued
```

The rows shown are the rows of the last check only. Earlier checks are not kept,
so the rows answer "what was still stuck at the end", which is the question that
matters.

Two rules keep an eventual invariant honest:

- **The statement must be a pure read of something that will change.** It runs
  many times. A statement with side effects is a write attempt, and one that
  reads a value that never changes waits the full timeout and then reports the
  same thing it would have reported at once.
- **The timeout is part of the run's cost.** A run in which the invariant never
  holds waits for the whole timeout before it fails. Set the timeout to the
  longest delay the system is allowed to have, and no longer.

For a worker you write yourself, [Testing a background worker](/docs/guides/background-workers)
walks through a complete example.

## Return the rows, not a count

```
The invariant "no-orphan-orders" counts the violations instead of returning
them, so it can never hold.
```

`SELECT count(*) FROM orders WHERE ...` returns one row saying zero. One row is
a violation, so an invariant written that way is red forever. Select the
offending rows themselves and the empty result is the pass.

The manifest refuses a bare count for that reason. A grouped aggregate is fine,
because `GROUP BY ... HAVING` returns no rows when nothing matches:

```sql
SELECT email, count(*) FROM users GROUP BY email HAVING count(*) > 1
```

## Why "returns no rows"

Because the answer carries the diagnosis. A boolean tells you something is
wrong; a set of rows tells you which ones, and the query that found them is a
query somebody can run again by hand.

## They must be read only

```
AF-AGT-011 Data rule no-orphan-orders is not read only.
  Next: Look under invariants in antifailure.yaml for the rule. Rewrite it as
        a single SELECT; data rules run inside a read only transaction.
```

Enforced rather than trusted. Every statement runs inside a transaction opened
`READ ONLY`, so the refusal comes from Postgres and not from us reading your
SQL and hoping. The manifest also refuses a statement that names a writing
keyword, which catches the common mistake early with a better message, but that
check cannot be complete: `SELECT do_the_thing()` names no keyword and writes,
because the writing is inside the function. The transaction is what makes the
promise true, and the transaction is rolled back either way.

A check that modified the data would change the thing the next check is about,
and a run whose result depends on check order is not a result.

## Timeouts

```
AF-AGT-010 Data rule no-orphan-orders did not finish within 30s.
```

Usually a sequential scan on a table that is large even after subsetting. Add
the index the query wants, or narrow it. An invariant that takes a minute runs
on every environment, and the cost lands on every pull request.

## What makes a good one

The things your application assumes and never checks. Foreign keys that are not
enforced by a constraint, totals that should agree with their line items,
states that should be unreachable together.

```sql
-- a subscription that is active with no payment method
SELECT s.id FROM subscriptions s
LEFT JOIN payment_methods p ON p.user_id = s.user_id
WHERE s.status = 'active' AND p.id IS NULL
```

Write one the first time a bug of that shape reaches production. It is the
cheapest possible regression test, and the intent is that it runs against every
branch afterwards.

Related: [agents](/docs/concepts/agents), [insights](/docs/concepts/insights).
