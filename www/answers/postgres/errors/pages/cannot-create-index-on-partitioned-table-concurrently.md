---
title: cannot create index on partitioned table "orders" concurrently
description: Build the index on each partition concurrently and attach them to an index on the parent. The full order of steps, and how to check the end.
message: cannot create index on partitioned table "%s" concurrently | cannot drop partitioned index "%s" concurrently
kind: migration
related: cannot-run-inside-a-transaction-block, unique-constraint-on-partitioned-table-must-include-partition-key
---
**`CONCURRENTLY` works for one real table at a time, and a partitioned table is only a frame around many. Make an empty index
on the parent, build one on each partition, and attach them.** Writes go on during the slow part.

```sql setup
CREATE TABLE orders (id integer, placed_on date, customer text) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_01 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
CREATE TABLE orders_2026_02 PARTITION OF orders FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

```sql fails
CREATE INDEX CONCURRENTLY orders_customer ON orders (customer);
```

## Step by step

`ONLY` makes the index on the parent and does not touch the partitions. It is marked as not valid for now:

```sql works
CREATE INDEX orders_customer ON ONLY orders (customer);
CREATE INDEX CONCURRENTLY orders_2026_01_customer ON orders_2026_01 (customer);
CREATE INDEX CONCURRENTLY orders_2026_02_customer ON orders_2026_02 (customer);
```

```sql works
ALTER INDEX orders_customer ATTACH PARTITION orders_2026_01_customer;
SELECT indexrelid::regclass AS index_name, indisvalid FROM pg_index
WHERE indexrelid = 'orders_customer'::regclass;
```

One partition is missing, so it is still not valid. The last one completes it:

```sql works
ALTER INDEX orders_customer ATTACH PARTITION orders_2026_02_customer;
SELECT indexrelid::regclass AS index_name, indisvalid FROM pg_index
WHERE indexrelid = 'orders_customer'::regclass;
```

A partition that you make from now on gets the index by itself:

```sql works
CREATE TABLE orders_2026_03 PARTITION OF orders FOR VALUES FROM ('2026-03-01') TO ('2026-04-01');
SELECT tablename, indexname FROM pg_indexes WHERE tablename LIKE 'orders_2026%' ORDER BY tablename;
```

## Do not forget one

Leave out a partition, and nothing complains. Queries on the other ones are quick, and one is slow. The check above is
the only thing that tells you, so make it the last step of the migration.

## Drop it again

```sql fails
DROP INDEX CONCURRENTLY orders_customer;
```

There is no way around for this one. The index on a partition cannot be dropped alone while it is attached. So take the short lock,
with a limit for the wait:

```sql works
SET lock_timeout = '2s';
DROP INDEX orders_customer;
```
