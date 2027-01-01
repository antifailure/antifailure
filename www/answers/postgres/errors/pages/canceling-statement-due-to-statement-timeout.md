---
title: canceling statement due to statement timeout
description: The statement ran longer than statement_timeout allows. Where the limit comes from, how to set it for one job, and how to see what took so long.
message: canceling statement due to statement timeout
kind: setting
related: canceling-statement-due-to-lock-timeout, canceling-statement-due-to-user-request, current-transaction-is-aborted
---
**The statement took longer than `statement_timeout`, and Postgres stopped it. What it had done is undone.** Find out whether it was
slow or whether it waited for a lock, before you raise the limit.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
INSERT INTO orders SELECT n, n % 100 FROM generate_series(1, 1000) n;
```

`pg_sleep` stands for a slow query here:

```sql fails
SET statement_timeout = '200ms';
SELECT count(*), pg_sleep(5) FROM orders;
```

## Where the limit comes from

```sql works
SELECT setting, unit, source FROM pg_settings WHERE name = 'statement_timeout';
```

`session` means the app, the pool or the migration tool has set it. `user` and `database` mean `ALTER ROLE` or `ALTER DATABASE`. Hosted
databases often have a limit for the role of the app. Postgres itself has none, and 0 means no limit.

## Only for one job

Do not raise the limit for all. `SET LOCAL` ends with the transaction, so the next user of the connection does not get it:

```sql works
BEGIN;
SET LOCAL statement_timeout = '10min';
SELECT count(*) FROM orders;
COMMIT;
SHOW statement_timeout;
```

## Slow or waiting?

The message does not say. Time in which the statement waits for a lock counts as well. So a tiny update can end like this, if another
transaction holds the row. While it runs, `wait_event_type` in `pg_stat_activity` says `Lock` in that case.

Set `lock_timeout` to a smaller value than `statement_timeout`. Then a wait for a lock ends with a message of its own, and you can tell
the two apart.

If it was slow, look at the plan with `EXPLAIN`. It does not run the query, so it is not stopped:

```sql works
EXPLAIN (COSTS OFF) SELECT * FROM orders WHERE total = 5;
```

## In a migration

`CREATE INDEX` and `ALTER TABLE` count as statements too. With `CREATE INDEX CONCURRENTLY`, a stop by the timeout leaves an index behind that
is not valid. Drop it before you try again. For such a job, switch the limit off in the session.

For `ALTER TABLE`, keep a short `lock_timeout`, so that it does not hold up all others while it waits. For `CREATE INDEX CONCURRENTLY`, switch
`lock_timeout` off as well. It waits for older transactions to end, and a timeout there leaves the same broken index behind.
