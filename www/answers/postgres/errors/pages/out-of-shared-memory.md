---
title: out of shared memory
description: Not the memory of the machine, but the table of locks is full. One transaction touched too many tables or took too many locks. What to raise or split.
message: out of shared memory
kind: setting
related: canceling-statement-due-to-lock-timeout, deadlock-detected, parameter-cannot-be-changed-without-restarting-the-server
---
**The place where Postgres keeps its locks is full. More memory for the machine does not help.** Do less in one transaction, or raise `max_locks_per_transaction` and restart the server. Until then, every session that needs a new lock can get this error.

It takes many locks to get here. This takes one for each number:

```sql fails
SELECT count(pg_advisory_xact_lock(n)) FROM generate_series(1, 200000) AS n;
```

These locks end with the transaction. So the repair is to work in parts, with a commit after each:

```sql works
SELECT count(pg_advisory_xact_lock(n)) FROM generate_series(1, 1000) AS n;
SELECT count(pg_advisory_xact_lock(n)) FROM generate_series(1001, 2000) AS n;
```

## How big the place is

```sql works
SELECT name, setting FROM pg_settings
WHERE name IN ('max_locks_per_transaction', 'max_connections', 'max_prepared_transactions') ORDER BY name;
```

The name is misleading. It is not a limit for one transaction. Postgres multiplies it by the number of connections and prepared transactions, and all sessions share the result. So one can use far more than `max_locks_per_transaction` while the others need little.

## Who fills it

- A query over a table with thousands of partitions. Each partition and each of its indexes is one lock, if the condition does not leave them out.
- A migration that creates, changes or drops thousands of tables in one transaction. Dropping a big schema is one of those.
- A dump. It locks all tables at the start.
- An app that takes advisory locks with `pg_advisory_lock` and never gives them back. Those stay until the connection ends.

See who has most of them at the moment:

```sql works
BEGIN;
SELECT count(pg_advisory_xact_lock(n)) FROM generate_series(1, 3) AS n;
SELECT locktype, mode, count(*) FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'advisory' GROUP BY 1, 2;
COMMIT;
```

Leave out the condition on `pid` and group by it, and you see all sessions. Locks on rows are not in this list. They are kept in the rows, so an update of a million rows does not fill the place.

## Raise it

```sql works
ALTER SYSTEM SET max_locks_per_transaction = 256;
```

It needs a restart. Raise it on the replicas first and on the main server last. Otherwise a replica stops applying changes, and it does not start again until its own value is high enough.

If the hint names `max_pred_locks_per_transaction`, another list is full. It belongs to transactions with `SERIALIZABLE`. Raise that setting then.

If the number of partitions grows each month, look at the query first. A condition on the key of the partitions keeps the number of locks small for ever.

```sql setup hidden
ALTER SYSTEM RESET max_locks_per_transaction;
```
