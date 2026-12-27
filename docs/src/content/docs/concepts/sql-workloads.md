---
title: Database load tests
description: Run many database clients against your change at once, and measure transactions per second, query time and lock waits.
sidebar:
  order: 13
---

`af load sql` opens many connections to your environment's database and runs
transactions on them. Use it when you change an index, a query, a lock or a database
setting. [Load testing](/docs/concepts/load) goes through your app, so it also measures
the app. This measures the database alone.

```yaml
load:
  sql:
    source: statement_statistics
    clients: 16
    duration: 2m
    think_time: 10ms
```

```
af load sql
```

The database holds masked, production shaped data. It does not run on production's
hardware, so compare runs with each other and not with production's numbers.

## Settings

These go under `load.sql`:

| Setting | Default | What it does |
| --- | --- | --- |
| `source` | `declared` | Where the queries come from: `declared` or `statement_statistics`. |
| `script` | none | The file that holds your transactions. Required with `declared`. |
| `clients` | `8` | How many connections run at once, up to 1,000. |
| `duration` | `60s` | How long to run, up to 15 minutes. |
| `transactions` | none | How many transactions each client runs. Use it in place of `duration`. |
| `think_time` | `0ms` | How long a client waits between transactions. |
| `writes` | `false` | Also replay writes from the statistics. |
| `max_statements` | `20` | How many statements to take from the statistics, up to 200. |
| `thresholds.mean_increase` | `0.25` | How much slower than its recorded average a transaction may be. |
| `thresholds.error_rate` | `0.01` | The share of transactions that may fail. |

`--concurrency`, `--duration`, `--transactions` and `--think-time` change these for one
run. With `--transactions` the run still stops at `duration`. `--only` runs the
transactions you name. Two runs with the same `--seed` run the
same sequence.

## Write the transactions yourself

Use this for writes, or when the exact values matter:

```yaml
load:
  sql:
    source: declared
    script: db/workload.yaml
    clients: 8
    duration: 60s
```

```yaml
sql_workload: storefront
description: the read path a storefront runs
transactions:
  - transaction: read one order
    weight: 8
    statements:
      - label: order by id
        sql: SELECT id, status, total FROM orders WHERE id = $1
        params:
          - query: SELECT id FROM orders
  - transaction: a merchant page
    weight: 2
    statements:
      - label: orders for a merchant
        sql: SELECT id, total FROM orders WHERE merchant_id = $1 ORDER BY created_at DESC LIMIT 20
        params:
          - int: {min: 1, max: 200}
      - label: the merchant
        sql: SELECT name FROM merchants WHERE id = $1
        params:
          - int: {min: 1, max: 200}
```

The statements of one transaction run in order between `BEGIN` and `COMMIT`. `weight`
decides how often a transaction runs compared with the others.

Each parameter uses one of these:

| Parameter | Where the value comes from |
| --------- | ------------------ |
| `int: {min, max}` | A whole number in the range, both ends included. |
| `text: {values: [...]}` | One of the strings you list. |
| `query: SELECT ...` | The first column of this query, which runs once at the start. |

Use `query` for ids, so each statement finds a real row. If the query returns nothing,
the run stops before it starts.

## Use the queries your app really ran

```yaml
load:
  sql:
    source: statement_statistics
    max_statements: 20
    thresholds:
      mean_increase: 0.25
```

This takes the statements from `pg_stat_statements` on your environment's database, and
runs the common ones more often. The statistics do not keep the original values, which
has two effects:

- **Writes are refused** unless you set `writes: true`. They would write made up values
  into the environment's database.
- **Reads use made up values of the right type.** Many will match no rows. Check the
  row count in the result, because a query that finds nothing is fast.

Values can be generated for `smallint`, `integer`, `bigint`, `numeric`, `real`,
`double precision`, `text`, `character varying`, `name`, `boolean`, `uuid`,
`date` and the two timestamp types.

Any other type, such as `jsonb`, is refused by name in the output of
`af load sql -o json`. Integers are from one to a million, or to 32,000 for `smallint`.
Strings are twelve lowercase letters, and timestamps fall in the five years after the
start of 2020.

A statement that no longer works on your schema, for example because you renamed a
column, is refused before the run starts. Postgres's message is in `-o json`.

## Read the result

```
Running a SQL workload

  declared statements, the read path a storefront runs.
  8 clients held 8 separate sessions, and the server had 7 of them inside a transaction at once (5 executing).
  231 transactions committed in 3.082s at 75.0 a second, 0 failed, 0 retried.
  Transaction p50 70.0ms, p95 341.0ms, p99 511.7ms. 281 statements touched 1193 rows.

  TRANSACTION      STATEMENT              RAN      P95  ROWS  ERRORS
  a merchant page  orders for a merchant   48  235.6ms   960       0
  a merchant page  the merchant            47  187.0ms    47       0
  read one order   order by id            186  121.2ms   186       0
```

This run was on a busy laptop with Postgres 18. The slowest statement is first.

- **Sessions** shows how many clients really overlapped. If only one was inside a
  transaction at a time, the run did not test concurrency.
- **Transactions a second** counts committed transactions only.
- **p50, p95 and p99** are the times that 50, 95 and 99 percent of transactions beat.
- **Retried** counts deadlocks and serialization failures. Each is tried again up to
  three times.

If nothing was committed, there is no speed to report and the command exits with an
error.

### Lock waits

The result also shows which statements waited for a lock, and which held it:

```
  6 times a client of this run queued for a lock, 3.6s of waiting between them across 3 backends.

    bump the counter / take the row
      waited on bump the counter / hold it
      queued on transactionid, ShareLock, 4 times, 3.6s
    bump the counter / take the row
      waited on another session on this database, idle in transaction
      queued on tuple on counters, ExclusiveLock, 2 times, 400ms
```

"Idle in transaction" means that a session held its locks while it did nothing.

Sessions and locks are sampled every 200 milliseconds, so short waits can be missed and
the counts are minimums. If the sampling could not start, the result says they were not
measured.

`af workload compare` compares the lock waits of two runs.

## Limits that fail the run

```yaml
load:
  sql:
    source: statement_statistics
    thresholds:
      mean_increase: 0.25
      error_rate: 0.01
```

`error_rate` works with both sources. Retries do not count as errors.

`mean_increase` needs the recorded averages, so it only works with
`statement_statistics` and is refused with `declared`. If it could not measure anything,
the command exits with an error.

## Compare with your base branch

```
af load compare --sql
```

This starts a second environment from your base branch with the same data, and runs the
same transactions on both:

```
  Latency is p50 / p95 / p99. The change and the verdict are on the p95.
  UNIT                     BASE       THIS BUILD  P95 CHANGE  MOVED     CAN SEE
  checkout       10 / 44 / 98ms  13 / 61 / 210ms      +38.6%  worse         19%
    insert item   4 / 12 / 30ms   5 / 44 / 180ms     +266.0%  worse         22%
```

`CAN SEE` is the smallest change the run could detect. The limits come from
`load.comparison.thresholds`, and `throughput_drop` uses committed transactions a second.
See [compare two builds](/docs/concepts/load#compare-two-builds).

`--concurrency`, `--transactions` and `--think-time` apply to both sides. `--scale` is
refused with `--sql`.

Some differences are not caused by your change:

- Writes change the data, so later rounds run on different tables than earlier ones.
- On a copy on write branch, the first write to a page is slower than later ones.
- Autovacuum and checkpoints can fall in one round and miss the other.

## Comparing two database builds

```
af load compare --sql --baseline-image postgres:17-alpine
```

This keeps your app the same and changes the Postgres image. `--image` sets it for your
side and `--baseline-image` for the other side. Both default to `database.image`. Use it
to test an extension, a patch or a new minor version.

Both sides use the same masked copy, written by the image in `database.image`. The report
says which image wrote it. Two images with different major versions are refused before
anything starts, because one cannot read the other's files.

If the other image cannot open the data for another reason, you get its own message:

```
AF-DB-044: The database build postgres:16-alpine could not open the data in
the safe database copy gv_20260927070738148927_rebase20. The server said: 2026-09-27
07:08:10.280 UTC [1] FATAL: database files are incompatible with server /
2026-09-27 07:08:10.280 UTC [1] DETAIL: The data directory was initialized by
PostgreSQL version 17, which is not compatible with this version 16.15.
```

Your build gives its own reason, such as a different block size or catalog version. The
example shows the form of the message. Two official images with different major versions are
refused earlier, as above.

Related: [load testing](/docs/concepts/load),
[compare with the last version](/docs/concepts/oracle),
[migration and query checks](/docs/concepts/insights).
