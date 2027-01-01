---
title: tables can have at most 1600 columns
description: Dropped columns still count, so a table with a few columns can hit the limit. How to see the real number and how to start again at zero.
message: tables can have at most %d columns
kind: migration
related: row-is-too-big, column-already-exists
---
**The limit counts every column that the table ever had, also the ones you dropped.** If your table looks small, something adds and drops
columns again and again. Only a new table starts to count from zero.

A job that adds a column for its work and drops it at the end gets there after some years. Here it runs 1598 times in a row:

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
INSERT INTO orders VALUES (1, 20);
```

```sql works
DO $$
BEGIN
  FOR n IN 1..1598 LOOP
    ALTER TABLE orders ADD COLUMN import_note text;
    ALTER TABLE orders DROP COLUMN import_note;
  END LOOP;
END $$;
SELECT * FROM orders;
```

Two columns, and there is no room for a third:

```sql fails
ALTER TABLE orders ADD COLUMN note text;
```

## See the real number

```sql works
SELECT count(*) FILTER (WHERE attisdropped) AS dropped,
       count(*) FILTER (WHERE NOT attisdropped) AS alive
FROM pg_attribute WHERE attrelid = 'orders'::regclass AND attnum > 0;
```

`VACUUM FULL` writes the table again but does not give the numbers back:

```sql works
VACUUM FULL orders;
SELECT relnatts FROM pg_class WHERE oid = 'orders'::regclass;
```

## Start again with a new table

```sql works
BEGIN;
LOCK TABLE orders;
CREATE TABLE orders_new (LIKE orders INCLUDING ALL);
INSERT INTO orders_new SELECT * FROM orders;
DROP TABLE orders;
ALTER TABLE orders_new RENAME TO orders;
COMMIT;
ALTER TABLE orders ADD COLUMN note text;
```

`LIKE` does not copy foreign keys, triggers, policies and rights. Views on the old table and foreign keys that point at it stop the `DROP`. Write
down what the table has before you start, and add it to the new one. Nobody can read or write the table until the `COMMIT`, which takes long if it is big.

Also look at where the `id` comes from. With `serial`, the new table still uses the sequence of the old one, and the `DROP` is refused. Run
`ALTER SEQUENCE orders_id_seq OWNED BY orders_new.id` before it. An identity column starts at 1 again in the new table, so set it to the highest number
with `setval`. If it is `GENERATED ALWAYS`, the copy needs `OVERRIDING SYSTEM VALUE`.

## If you really have 1600 columns

Then another table for each group of columns, or one `jsonb` column for the fields that are seldom used, is the way out. A wide table
often meets [another limit](/answers/postgres/errors/row-is-too-big) even earlier, the size of one row.
