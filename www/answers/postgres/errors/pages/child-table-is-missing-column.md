---
title: table "orders_2026_02" contains column "note" not found in parent "orders"
description: A table can only become a partition when its columns match the parent. How to list the differences and which side to change.
message: table "%s" contains column "%s" not found in parent "%s" | child table is missing column "%s" | child table "%s" has different type for column "%s" | column "%s" in child table "%s" must be marked NOT NULL | column "%s" in child table must be marked NOT NULL
kind: migration
related: partition-constraint-is-violated-by-some-row, cannot-add-column-to-a-partition, is-not-partitioned
---
**The table that you attach does not have the same columns as the parent.** Postgres stops at the first difference, so compare all columns at
once and then change the table. Their order does not matter, but the name and the type do, and what is `NOT NULL` in the parent has to be `NOT NULL` here.

```sql setup
CREATE TABLE orders (id bigint NOT NULL, placed_on date NOT NULL, total numeric) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_02 (id integer, placed_on date NOT NULL, note text);
```

```sql fails
ALTER TABLE orders ATTACH PARTITION orders_2026_02 FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

## Compare all of it

This shows only the columns that are not the same on both sides:

```sql works
SELECT coalesce(p.attname, c.attname) AS column_name,
       format_type(p.atttypid, p.atttypmod) AS in_parent, p.attnotnull AS required,
       format_type(c.atttypid, c.atttypmod) AS in_table, c.attnotnull AS required_too
FROM (SELECT * FROM pg_attribute WHERE attrelid = 'orders'::regclass AND attnum > 0 AND NOT attisdropped) p
FULL JOIN (SELECT * FROM pg_attribute WHERE attrelid = 'orders_2026_02'::regclass AND attnum > 0 AND NOT attisdropped) c
  ON c.attname = p.attname
WHERE (p.atttypid, p.atttypmod, p.attnotnull) IS DISTINCT FROM (c.atttypid, c.atttypmod, c.attnotnull)
ORDER BY 1;
```

Without the list, you would find them one after the other:

```sql fails
ALTER TABLE orders_2026_02 DROP COLUMN note;
ALTER TABLE orders ATTACH PARTITION orders_2026_02 FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

```sql fails
ALTER TABLE orders_2026_02 ALTER COLUMN id TYPE bigint;
ALTER TABLE orders ATTACH PARTITION orders_2026_02 FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

```sql fails
ALTER TABLE orders_2026_02 ALTER COLUMN id SET NOT NULL;
ALTER TABLE orders ATTACH PARTITION orders_2026_02 FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

```sql works
ALTER TABLE orders_2026_02 ADD COLUMN total numeric;
ALTER TABLE orders ATTACH PARTITION orders_2026_02 FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

`DROP COLUMN note` deletes what was in it. If somebody needs the notes, add the column to `orders` instead. Another type
usually means that Postgres writes the whole table again and locks it for that time, so do it before the table is in use.

## Start with a copy

For a new table, let Postgres write the columns down:

```sql works
CREATE TABLE orders_2026_03 (LIKE orders INCLUDING ALL);
ALTER TABLE orders ATTACH PARTITION orders_2026_03 FOR VALUES FROM ('2026-03-01') TO ('2026-04-01');
```

If the parent has an identity column, write `INCLUDING ALL EXCLUDING IDENTITY`. From Postgres 17 on, a table with an identity of its
own cannot be attached.

A partition that was detached a year ago is a typical source of this message. The parent has got new columns since then, and the
old partition did not.
