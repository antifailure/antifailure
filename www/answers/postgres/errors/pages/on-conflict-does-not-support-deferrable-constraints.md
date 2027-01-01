---
title: ON CONFLICT does not support deferrable unique constraints/exclusion constraints as arbiters
description: The unique constraint was made DEFERRABLE, so an upsert cannot rely on it. How to see that, and how to swap the constraint.
message: ON CONFLICT does not support deferrable unique constraints/exclusion constraints as arbiters
kind: query
related: duplicate-key-value-violates-unique-constraint, on-conflict-cannot-affect-row-a-second-time, conflicting-key-value-violates-exclusion-constraint
---
**The unique constraint that `ON CONFLICT` should use was made `DEFERRABLE`. Such a constraint may be checked only at the end, and an upsert
needs the answer at once.** Make the constraint a normal one. A second unique index next to it does not help.

```sql setup
CREATE TABLE menu (id integer PRIMARY KEY, place integer, CONSTRAINT menu_place_key UNIQUE (place) DEFERRABLE);
INSERT INTO menu VALUES (1, 1), (2, 2);
```

```sql fails
INSERT INTO menu VALUES (3, 1) ON CONFLICT (place) DO NOTHING;
```

`DEFERRABLE` alone is enough. It does not matter that this transaction has not put anything off:

```sql works
SELECT conname, condeferrable, condeferred FROM pg_constraint WHERE conrelid = 'menu'::regclass AND contype = 'u';
```

## Why somebody made it deferrable

It allows two rows to swap their places. With a normal constraint, the first row that changes is in the way of the second:

```sql works
UPDATE menu SET place = 3 - place;
SELECT * FROM menu ORDER BY id;
```

So find out if your app needs that before you change it.

## A second index does not help

Postgres takes every unique index that fits `(place)`, also the deferrable one:

```sql fails
CREATE UNIQUE INDEX menu_place_idx ON menu (place);
INSERT INTO menu VALUES (3, 1) ON CONFLICT (place) DO NOTHING;
```

And with that index, rows cannot always swap their places any more. So take it away again:

```sql works
DROP INDEX menu_place_idx;
```

## If nobody needs it

`ALTER CONSTRAINT` only works for foreign keys, so the constraint has to be made again:

```sql works
ALTER TABLE menu DROP CONSTRAINT menu_place_key, ADD CONSTRAINT menu_place_key UNIQUE (place);
INSERT INTO menu VALUES (3, 1) ON CONFLICT (place) DO NOTHING;
```

`INSERT 0 0` means that the place was taken. On a big table, [build the index first and then attach it](/answers/postgres/add-unique-constraint), because the
statement above stops all reads and writes until the new index is ready.

## If you need both

An upsert can use another key of the table, such as the primary key. Name it, and the deferrable constraint is still checked as
always.
