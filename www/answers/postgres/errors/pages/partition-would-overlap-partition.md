---
title: partition "orders_2026_02" would overlap partition "orders_2026_01"
description: Two partitions would hold the same values. The upper end of a range does not belong to it, which is the usual reason for the mistake.
message: partition "%s" would overlap partition "%s" | partition "%s" conflicts with existing default partition "%s"
kind: migration
related: empty-range-bound-specified-for-partition, updated-partition-constraint-for-default-partition, is-already-a-partition
---
**A row can only have one home, so the ranges of two partitions must not touch the same value.** `TO` is the first value
that no longer belongs to the partition. So the next one starts with exactly the same date.

```sql setup
CREATE TABLE orders (id integer, placed_on date) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_01 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2026-02-02');
```

Somebody wanted to be sure that February 1 is not lost:

```sql fails
CREATE TABLE orders_2026_02 PARTITION OF orders FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

## See what is there

```sql works
SELECT c.relname, pg_get_expr(c.relpartbound, c.oid) AS bounds
FROM pg_class c JOIN pg_inherits i ON i.inhrelid = c.oid
WHERE i.inhparent = 'orders'::regclass ORDER BY c.relname;
```

## Repair the first one

A range cannot be changed. Detach the partition and attach it again with the right end. The rows stay in it:

```sql works
BEGIN;
ALTER TABLE orders DETACH PARTITION orders_2026_01;
ALTER TABLE orders ATTACH PARTITION orders_2026_01 FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
CREATE TABLE orders_2026_02 PARTITION OF orders FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
COMMIT;
```

If there are rows for February 1 in the old partition, the `ATTACH` stops. Move them first.

Nobody can use `orders` until the `COMMIT`, and `ATTACH` reads the whole partition to check its rows. For a big one, add a `CHECK` with the new bounds
before, as in ["orders" is not partitioned](/answers/postgres/errors/is-not-partitioned).

## A job that makes partitions

Often a job runs twice and makes a partition for a month that exists. If the name is the same, you hear that the relation
already exists. If the name is different, you get this message instead. Here one job writes `2026_02` and the other
`2026_2`:

```sql fails
CREATE TABLE orders_2026_2 PARTITION OF orders FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

`IF NOT EXISTS` only looks at the name, so it does not help here. Compare the bounds with the query above.

## Two defaults

The partition for everything else can also be there only once:

```sql setup
CREATE TABLE orders_rest PARTITION OF orders DEFAULT;
```

```sql fails
CREATE TABLE orders_other PARTITION OF orders DEFAULT;
```

```sql works
SELECT partdefid::regclass AS default_partition
FROM pg_partitioned_table WHERE partrelid = 'orders'::regclass;
```
