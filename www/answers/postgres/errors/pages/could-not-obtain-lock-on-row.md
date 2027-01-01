---
title: could not obtain lock on row in relation "orders"
description: NOWAIT found the row or table locked by somebody else and gave up at once. When to try again, and when SKIP LOCKED is what you want.
message: could not obtain lock on row in relation "%s" | could not obtain lock on relation "%s"
kind: query
related: canceling-statement-due-to-lock-timeout, deadlock-detected, can-only-be-used-in-transaction-blocks
---
**You asked with `NOWAIT`, and another transaction has the row. This is the answer that you asked for and not a fault.** Try again in a moment, tell the user that somebody else is working on it, or take another row with `SKIP LOCKED`.

```sql setup
CREATE TABLE jobs (id integer PRIMARY KEY, task text);
INSERT INTO jobs VALUES (1, 'send invoice'), (2, 'send reminder');
```

One worker holds the first job:

```sql works b
BEGIN;
SELECT * FROM jobs WHERE id = 1 FOR UPDATE;
```

```sql fails
SELECT * FROM jobs WHERE id = 1 FOR UPDATE NOWAIT;
```

If you were in a transaction, it is broken now. Roll it back before you go on.

## You want any free row

For a queue, it does not matter which job a worker gets. `SKIP LOCKED` passes over the ones that are taken:

```sql works
SELECT * FROM jobs ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED;
```

Do not use it for reports or sums. Rows are missing from the answer, and nothing says so.

## You can wait a little

Between "at once" and "for ever" there is `lock_timeout`. It waits, and then it stops with another message:

```sql works
SET lock_timeout = '2s';
SELECT * FROM jobs WHERE id = 2 FOR UPDATE;
RESET lock_timeout;
```

## A whole table

```sql fails
BEGIN;
LOCK TABLE jobs IN ACCESS EXCLUSIVE MODE NOWAIT;
```

Even one locked row stops this. Here is who holds a lock on the table:

```sql works
ROLLBACK;
SELECT a.state, l.mode, left(a.query, 30) AS last_query
FROM pg_locks l JOIN pg_stat_activity a USING (pid)
WHERE l.relation = 'jobs'::regclass AND a.pid <> pg_backend_pid();
```

When the other transaction ends, the lock is free:

```sql works b
COMMIT;
```

```sql works
SELECT * FROM jobs WHERE id = 1 FOR UPDATE NOWAIT;
```

A lock that stays for minutes mostly belongs to a transaction that waits for something outside, such as a payment service or a person at a form. Do such things before or after the transaction.
