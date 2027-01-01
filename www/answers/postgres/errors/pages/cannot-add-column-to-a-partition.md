---
title: cannot add column to a partition
description: All partitions share the columns and rules of the parent, so change the parent. What is still allowed on a single partition.
message: cannot add column to a partition | cannot drop inherited column "%s" | cannot rename inherited column "%s" | cannot alter inherited column "%s" | cannot drop inherited constraint "%s" of relation "%s"
kind: migration
related: child-table-is-missing-column, cannot-drop-column-because-it-is-part-of-the-partition-key, column-already-exists
---
**A partition always has the same columns as its parent. Change the parent, and all partitions change with it.** One statement is enough. Do not
write a loop over the partitions.

```sql setup
CREATE TABLE orders (
  id integer, placed_on date, total integer,
  CONSTRAINT total_positive CHECK (total >= 0)
) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_01 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
```

```sql fails
ALTER TABLE orders_2026_01 ADD COLUMN note text;
```

```sql works
ALTER TABLE orders ADD COLUMN note text;
SELECT table_name, column_name FROM information_schema.columns
WHERE column_name = 'note' ORDER BY table_name;
```

## The same for all other changes

```sql fails
ALTER TABLE orders_2026_01 DROP COLUMN note;
```

```sql fails
ALTER TABLE orders_2026_01 RENAME COLUMN note TO remark;
```

```sql fails
ALTER TABLE orders_2026_01 ALTER COLUMN total TYPE bigint;
```

```sql fails
ALTER TABLE orders_2026_01 DROP CONSTRAINT total_positive;
```

On the parent all of them work:

```sql works
ALTER TABLE orders RENAME COLUMN note TO remark;
ALTER TABLE orders ALTER COLUMN total TYPE bigint;
ALTER TABLE orders DROP CONSTRAINT total_positive;
ALTER TABLE orders DROP COLUMN remark;
```

The parent and all partitions are locked while such a statement runs. A change of type such as `integer` to `bigint` writes all of
them again in one go, so for a big table that is the longest wait you can cause.

## What one partition may have for itself

Defaults, indexes and extra rules can differ. Remember that a default of a partition only counts when a row is written straight into the
partition, and not through the parent:

```sql works
ALTER TABLE orders_2026_01 ALTER COLUMN total SET DEFAULT 0;
CREATE INDEX orders_2026_01_total ON orders_2026_01 (total);
INSERT INTO orders (id, placed_on) VALUES (1, '2026-01-05');
INSERT INTO orders_2026_01 (id, placed_on) VALUES (2, '2026-01-05');
SELECT id, total FROM orders ORDER BY id;
```

If one part of the data really needs other columns, it does not belong in this table. Detach it. Its rows are then no longer
in the answers from `orders`:

```sql works
ALTER TABLE orders DETACH PARTITION orders_2026_01;
ALTER TABLE orders_2026_01 ADD COLUMN note text;
```
