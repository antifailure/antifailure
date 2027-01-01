---
title: empty range bound specified for partition "orders_2026_01_31"
description: The start and the end of the range are the same or in the wrong order. For one day, the end has to be the day after.
message: empty range bound specified for partition "%s"
kind: migration
related: partition-would-overlap-partition, unique-constraint-on-partitioned-table-must-include-partition-key
---
**No value fits into this range, because the end does not belong to it.** For a partition of one day, write the next day after
`TO`. For a month, write the first day of the next month.

```sql setup
CREATE TABLE orders (id integer, placed_on date) PARTITION BY RANGE (placed_on);
```

This looks like "January 31", but it is nothing:

```sql fails
CREATE TABLE orders_2026_01_31 PARTITION OF orders FOR VALUES FROM ('2026-01-31') TO ('2026-01-31');
```

```sql works
CREATE TABLE orders_2026_01_31 PARTITION OF orders FOR VALUES FROM ('2026-01-31') TO ('2026-02-01');
```

You get the same message when the two are the wrong way round. In December that happens when a script adds 1 to the month and forgets the
year:

```sql fails
CREATE TABLE orders_2026_12 PARTITION OF orders FOR VALUES FROM ('2026-12-01') TO ('2026-01-01');
```

## Let Postgres count

`interval` knows how long a month is and when the year ends:

```sql works
SELECT format(
  'CREATE TABLE %I PARTITION OF orders FOR VALUES FROM (%L) TO (%L)',
  'orders_' || to_char(month, 'YYYY_MM'), month::date, (month + interval '1 month')::date
)
FROM generate_series(date '2026-11-01', date '2027-01-01', interval '1 month') AS month \gexec
```

```sql works
SELECT c.relname, pg_get_expr(c.relpartbound, c.oid) AS bounds
FROM pg_class c JOIN pg_inherits i ON i.inhrelid = c.oid
WHERE i.inhparent = 'orders'::regclass ORDER BY c.relname;
```

## The mistake without an error

A month that ends on its last day is accepted, and this is the more dangerous one. The rows of that day have no
partition:

```sql works
CREATE TABLE orders_2026_03 PARTITION OF orders FOR VALUES FROM ('2026-03-01') TO ('2026-03-31');
```

It works for 30 days. On March 31 every insert fails, because no partition is found for the row. So look at the bounds of all partitions
when you find this mistake in one of them.
