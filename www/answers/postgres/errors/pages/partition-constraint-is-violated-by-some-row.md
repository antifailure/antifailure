---
title: partition constraint of relation "orders_2026_01" is violated by some row
description: The table you attach has a row outside the range you gave. How to find it, where it belongs, and how to attach without a long lock.
message: partition constraint of relation "%s" is violated by some row
kind: migration
related: updated-partition-constraint-for-default-partition, child-table-is-missing-column, partition-would-overlap-partition
---
**The table that you attach holds a row that does not belong in this partition.** Find the rows outside of the range, move them to where they
belong, and attach again. An empty value is outside of every range.

```sql setup
CREATE TABLE orders (id integer, placed_on date) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_01 (id integer, placed_on date);
INSERT INTO orders_2026_01 VALUES (1, '2026-01-10'), (2, '2026-02-01'), (3, NULL);
```

```sql fails
ALTER TABLE orders ATTACH PARTITION orders_2026_01 FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
```

## Find the rows

Do not forget the empty ones. A comparison with `NULL` is never true, so they would be missing from the list:

```sql works
SELECT id, placed_on FROM orders_2026_01
WHERE placed_on IS NULL OR placed_on < '2026-01-01' OR placed_on >= '2026-02-01';
```

February 1 is the end of the range and not a part of it. This one row is the most frequent case.

## Move them

```sql works
CREATE TABLE orders_2026_02 PARTITION OF orders FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
WITH moved AS (
  DELETE FROM orders_2026_01 WHERE placed_on >= '2026-02-01' RETURNING *
)
INSERT INTO orders SELECT * FROM moved;
UPDATE orders_2026_01 SET placed_on = '2026-01-10' WHERE placed_on IS NULL;
```

For the order without a date you need a decision and not a trick. Here somebody looked it up.

## Attach without a long wait

`ATTACH` reads the whole new table to be sure. If the table already has a rule that says the same, it does not have to. Add that
rule in the quiet way first:

```sql works
ALTER TABLE orders_2026_01 ADD CONSTRAINT in_january
  CHECK (placed_on IS NOT NULL AND placed_on >= '2026-01-01' AND placed_on < '2026-02-01') NOT VALID;
ALTER TABLE orders_2026_01 VALIDATE CONSTRAINT in_january;
ALTER TABLE orders ATTACH PARTITION orders_2026_01 FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
ALTER TABLE orders_2026_01 DROP CONSTRAINT in_january;
```

`NOT NULL` has to be a part of the rule. Without it, Postgres does not trust the rule and reads the table after all.

If the parent has a default partition, Postgres locks that one and reads it too, to see that no row in it belongs to the new partition. A
`CHECK` on the default partition that rules out this range saves that.
