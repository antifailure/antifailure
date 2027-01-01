---
title: canceling statement due to lock timeout
description: Your statement waited for a lock longer than lock_timeout allows, so Postgres gave up. How to find the session that is in the way.
message: canceling statement due to lock timeout
kind: migration
related: deadlock-detected, current-transaction-is-aborted
---
**Another session had the table or the row locked for longer than your `lock_timeout`, so Postgres gave up.**
The statement changed nothing, with one exception below. Find the session that is in the way, or try again in a moment.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text);
INSERT INTO orders VALUES (1, 'paid');
```

One session has only read the table, but its transaction is still open:

```sql works b
BEGIN;
SELECT status FROM orders;
```

A migration in another session cannot get the table to itself:

```sql fails
SET lock_timeout = '500ms';
ALTER TABLE orders ADD COLUMN note text;
```

## Find who is in the way

Run this while the statement waits, or right after. It lists the sessions that hold a lock on the table:

```sql works
SELECT a.state, l.mode, left(a.query, 40) AS last_query
FROM pg_locks l
JOIN pg_stat_activity a USING (pid)
WHERE l.relation = 'orders'::regclass AND l.granted;
```

`idle in transaction` is the usual answer. An app or a person opened a transaction, ran a query and never ended it.
Add `a.pid` to the list to know which one, and end it with `SELECT pg_terminate_backend(pid);` if you are sure that
nobody needs it.

## Then try again

```sql works b
COMMIT;
```

```sql works
ALTER TABLE orders ADD COLUMN note text;
```

## Do not simply remove the timeout

It looks like the timeout is the problem, but it protects your app. A schema change that waits also stops every
query that comes after it, even plain reads. Without a timeout, one forgotten session can stop the whole table.

The exception is `CREATE INDEX CONCURRENTLY`. If the timeout stops it, a broken index can stay behind. Drop that index before
you try again.

Keep the timeout short, two or three seconds, and run the migration again if it gives up. A few tries with a pause between
them nearly always find a gap.

`canceling statement due to statement timeout` is another message, with SQLSTATE `57014`. There the statement itself
took too long, and not the wait for a lock.
