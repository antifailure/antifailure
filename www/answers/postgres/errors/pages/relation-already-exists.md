---
title: relation "orders" already exists
description: The name is taken by a table, index, view or sequence. Why IF NOT EXISTS can hide a wrong table, and how to see what is really there.
message: relation "%s" already exists | relation "%s" already exists in schema "%s"
kind: migration
related: column-already-exists, type-already-exists, constraint-already-exists
---
**Something with this name is already in the schema. It can be a table, but also an index, a view or a sequence.**
Look at what is there before you drop or skip anything. Often a migration ran before, or somebody made the table by hand.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, placed_on date);
```

```sql fails
CREATE TABLE orders (id bigint PRIMARY KEY, placed_on date, total numeric);
```

## See what has the name

`r` is a table, `p` a partitioned table, `i` an index, `v` a view, `m` a materialized view and `S` a sequence:

```sql works
SELECT relname, relkind, relnamespace::regnamespace AS schema
FROM pg_class WHERE relname = 'orders';
```

## IF NOT EXISTS looks at the name only

This makes the error go away, and that is the problem with it:

```sql works
CREATE TABLE IF NOT EXISTS orders (id bigint PRIMARY KEY, placed_on date, total numeric);
SELECT column_name, data_type FROM information_schema.columns
WHERE table_name = 'orders' ORDER BY ordinal_position;
```

The old table is still there, `id` is still an `integer` and there is no `total`. The migration counts as done, and
the app fails later. Use it only when you know that the old table has the right columns. Otherwise change the table that
you have:

```sql works
ALTER TABLE orders ADD COLUMN IF NOT EXISTS total numeric;
```

## An index can take the name too

Tables, indexes, views and sequences share their names within a schema:

```sql fails
CREATE INDEX orders ON orders (placed_on);
```

If you leave the name out, Postgres picks a free one:

```sql works
CREATE INDEX ON orders (placed_on);
CREATE INDEX ON orders (placed_on);
SELECT indexname FROM pg_indexes WHERE tablename = 'orders' ORDER BY indexname;
```

That has a danger of its own. Run the same line twice and you have the same index twice, without a word.

## When you move a table

`SET SCHEMA` needs the name to be free in the new place:

```sql setup
CREATE SCHEMA archive;
CREATE TABLE archive.orders (id integer);
```

```sql fails
ALTER TABLE orders SET SCHEMA archive;
```

Rename one of them first:

```sql works
ALTER TABLE archive.orders RENAME TO orders_2025;
ALTER TABLE orders SET SCHEMA archive;
```
