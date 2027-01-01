---
title: cannot detach partitions concurrently when a default partition exists
description: DETACH CONCURRENTLY and a default partition do not go together. How to detach with a short lock instead, and what to do after a broken try.
message: cannot detach partitions concurrently when a default partition exists
kind: migration
related: is-already-a-partition, updated-partition-constraint-for-default-partition, cannot-run-inside-a-transaction-block
---
**The table has a default partition, and with one of those the quiet way to detach is not possible.** Use the plain `DETACH` with a `lock_timeout`. It usually has no rows to
read, so the lock is short once it gets it.

```sql setup
CREATE TABLE orders (id integer, placed_on date) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_01 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
CREATE TABLE orders_rest PARTITION OF orders DEFAULT;
INSERT INTO orders VALUES (1, '2026-01-10');
```

```sql fails
ALTER TABLE orders DETACH PARTITION orders_2026_01 CONCURRENTLY;
```

When a partition goes away, its range belongs to the default partition from then on. The concurrent way works in two steps, and between them it would not be clear where a new row
for January belongs.

## Detach with a limit

```sql works
SET lock_timeout = '2s';
ALTER TABLE orders DETACH PARTITION orders_2026_01;
```

The problem with the plain form is not the work but the wait. It needs the table for itself, and while it waits for a long query, all others wait
behind it. The timeout ends that after two seconds. Then try again at a quieter moment. If another table has a foreign key to this one, Postgres also has to check that no row there
points into the partition, and that takes longer.

A row for January now lands in the default partition, without an error:

```sql works
INSERT INTO orders VALUES (2, '2026-01-11');
SELECT tableoid::regclass AS partition, id FROM orders;
```

If you do not want that, stop the app from writing old dates before you detach.

## Without a default partition

If the default partition is empty and you do not need it, take it away. Then the concurrent form works. (The `DELETE` is only here because of our test row. In your table, look at the rows first.)

```sql setup
DELETE FROM orders_rest;
CREATE TABLE orders_2026_02 PARTITION OF orders FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

```sql works
DROP TABLE orders_rest;
ALTER TABLE orders DETACH PARTITION orders_2026_02 CONCURRENTLY;
```

It cannot run inside a transaction. If it is stopped in the middle, the partition is only half detached. Finish it with `DETACH PARTITION ... FINALIZE`. You see
such a partition in `pg_inherits`, where `inhdetachpending` is true.
