---
title: "orders_2026_01" is already a partition
description: You attached a partition twice, or detached one that is not attached. How to see where a table belongs, and why a detach is not a delete.
message: "%s" is already a partition | relation "%s" is not a partition of relation "%s"
kind: migration
related: partition-would-overlap-partition, cannot-detach-partitions-concurrently, is-not-partitioned
---
**The table belongs to a partitioned table already, so it cannot be attached again.** It can be in one place only. Look up its parent. If it is the right one, the
work was done before.

```sql setup
CREATE TABLE orders (id integer, placed_on date) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_archive (id integer, placed_on date) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_01 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
INSERT INTO orders VALUES (1, '2026-01-10');
```

```sql fails
ALTER TABLE orders_archive ATTACH PARTITION orders_2026_01 FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
```

`CREATE TABLE ... PARTITION OF` already attaches the new table. A script that calls `ATTACH` after it does the work twice.

## Find the parent

```sql works
SELECT inhrelid::regclass AS partition, inhparent::regclass AS parent, inhdetachpending
FROM pg_inherits WHERE inhrelid = 'orders_2026_01'::regclass;
```

## Move it to another parent

```sql works
BEGIN;
ALTER TABLE orders DETACH PARTITION orders_2026_01;
ALTER TABLE orders_archive ATTACH PARTITION orders_2026_01 FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
COMMIT;
SELECT count(*) FROM orders_archive;
```

`DETACH` deletes nothing. The table goes on as a table of its own, with its rows. It only disappears from the answers of the
parent.

## The other way round

If the first step of a clean up worked and the second did not, the next run finds nothing to detach:

```sql fails
ALTER TABLE orders DETACH PARTITION orders_2026_01;
```

There is no `IF EXISTS` for `DETACH`. So ask first:

```sql works
SELECT EXISTS (
  SELECT FROM pg_inherits
  WHERE inhrelid = 'orders_2026_01'::regclass AND inhparent = 'orders'::regclass
) AS is_attached;
```

If you only want the old rows gone, you do not need the detach. `DROP TABLE orders_2026_01` removes the partition and its data in one step. It takes a
strong lock on the parent for a moment, and the rows are gone for good.
