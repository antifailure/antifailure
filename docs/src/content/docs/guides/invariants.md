---
title: Invariants
description: Statements about your data that must be true after agents have used the application.
sidebar:
  order: 11
---

An invariant is a read only query that must return no rows. It is asked of the
environment's own database after the workflows have finished. It catches a flow
that looks correct on the screen and leaves wrong data behind.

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

## When they run

After the workflows, in `af test` and in `af ci`, against the environment's own
branch. The workflows are the part that changes the data, so asking before them
would be asking about the golden.

They are not asked during the workflows. Data that is wrong for a moment and
correct again by the end is not reported.

`af invariants` asks them on their own, which is what you want while writing
one, after a migration, or when a run failed and you want to know whether the
data is the reason.

```
$ af invariants

  invariants
  fail  no-orphaned-orders           does not hold
      Every order belongs to a customer that exists.
      order_id  customer_id
      5  999999
      6  999998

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

Without `timeout` the invariant is asked once, as shown above. With it:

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
      id  status
      17  queued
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
