---
title: "orders" is not partitioned
description: PARTITION OF needs a parent that was made with PARTITION BY. A normal table cannot be converted, but it can become the first partition.
message: "%s" is not partitioned
kind: migration
related: child-table-is-missing-column, partition-constraint-is-violated-by-some-row, cannot-drop-column-because-it-is-part-of-the-partition-key
---
**The parent is an ordinary table, and Postgres cannot turn it into a partitioned one.** Make a new partitioned table with the old name and attach the old
table to it as the first partition. No row has to be copied for that.

```sql setup
CREATE TABLE orders (id integer NOT NULL, placed_on date NOT NULL, total integer);
INSERT INTO orders VALUES (1, '2025-11-10', 20), (2, '2025-12-24', 35);
```

```sql fails
CREATE TABLE orders_2026 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
```

The word `PARTITION BY` has to be there when the table is created. `ALTER TABLE` has nothing to add it later.

## Turn the old table into a partition

First tell Postgres that all old rows are before 2026. This can run while the app works, and it saves the long check later. It only saves it if `placed_on` is `NOT NULL`, as it is here:

```sql works
ALTER TABLE orders ADD CONSTRAINT before_2026 CHECK (placed_on < '2026-01-01') NOT VALID;
ALTER TABLE orders VALIDATE CONSTRAINT before_2026;
```

From now on `orders` refuses a new row for 2026, so do this close to the switch and with an end that is still in the future for your
app. The switch itself is quick:

```sql works
BEGIN;
ALTER TABLE orders RENAME TO orders_old;
CREATE TABLE orders (LIKE orders_old INCLUDING DEFAULTS) PARTITION BY RANGE (placed_on);
ALTER TABLE orders ATTACH PARTITION orders_old FOR VALUES FROM (MINVALUE) TO ('2026-01-01');
CREATE TABLE orders_2026 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
COMMIT;
```

```sql works
INSERT INTO orders VALUES (3, '2026-01-05', 50);
SELECT tableoid::regclass AS partition, count(*) FROM orders GROUP BY 1 ORDER BY 1;
```

## What this leaves out

- Rights, indexes, triggers, policies and views stay with the old table. Give them to the new one in the same transaction.
- If `id` is an identity column, the new table does not get the numbering. From Postgres 17 on, the `ATTACH` is refused as well. Take it from the old
  table with `ALTER COLUMN id DROP IDENTITY`, and add it to the new one with a start above the highest `id`.
- Foreign keys of other tables still point at the old table. They have to be made again.
- A primary key has to contain `placed_on`, or the new table cannot have one.

Try it on a copy with the real size first, because each of these has its own locks.

## You meant inheritance

Older databases split tables with `INHERITS` and triggers. Such a parent is an ordinary table too, so you get the same message for it. There you add
a new child with `CREATE TABLE ... INHERITS`, or you move to real partitions.
The way above does not work for such a parent, because a table with children cannot be attached. Cut each child off with
`ALTER TABLE child NO INHERIT parent`, and attach the children one by one to a new partitioned table.
