---
title: cannot drop column "placed_on" because it is part of the partition key of relation "orders"
description: The column decides in which partition a row is stored. You can rename it, but for another type or key you need a new table.
message: cannot drop column "%s" because it is part of the partition key of relation "%s" | cannot alter column "%s" because it is part of the partition key of relation "%s"
kind: migration
related: cannot-add-column-to-a-partition, is-not-partitioned, unique-constraint-on-partitioned-table-must-include-partition-key
---
**This column decides which partition a row goes to, so it can neither be dropped nor get another type.** The way a table is split cannot be
changed. Make a new partitioned table and move the rows.

```sql setup
CREATE TABLE orders (id integer, placed_on date, total integer) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_01 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
INSERT INTO orders VALUES (1, '2026-01-10', 20);
```

```sql fails
ALTER TABLE orders DROP COLUMN placed_on;
```

```sql fails
ALTER TABLE orders ALTER COLUMN placed_on TYPE timestamptz;
```

Which columns are they? With an expression in the key it is not always easy to see:

```sql works
SELECT pg_get_partkeydef('orders'::regclass);
```

A new name is no problem, and the key follows it:

```sql works
ALTER TABLE orders RENAME COLUMN placed_on TO ordered_on;
SELECT pg_get_partkeydef('orders'::regclass);
```

## A new table with the right type

```sql works
CREATE TABLE orders_new (id integer, ordered_on timestamptz, total integer) PARTITION BY RANGE (ordered_on);
CREATE TABLE orders_new_2026_01 PARTITION OF orders_new
  FOR VALUES FROM ('2026-01-01 00:00:00+00') TO ('2026-02-01 00:00:00+00');
INSERT INTO orders_new SELECT id, ordered_on::timestamp AT TIME ZONE 'UTC', total FROM orders;
```

```sql works
BEGIN;
ALTER TABLE orders RENAME TO orders_old;
ALTER TABLE orders_new RENAME TO orders;
COMMIT;
SELECT id, total FROM orders;
```

Rows that the app writes during the copy are not in the new table. Copy the finished months while the app runs, then stop writing for the last one,
copy it and switch the names. Keep the old table until you have compared the counts.

The new table above has only the columns. Give it the keys, indexes, triggers and rights of the old one before you switch. Views and foreign keys of other tables
still point at the old table after the change of names, so make them again.

## Write the time zone into the bounds

With `timestamptz`, the start of a month depends on the `timezone` of the session that makes the partition. The `+00` above fixes that. Without
it, two people can make two partitions that overlap or leave a gap.
