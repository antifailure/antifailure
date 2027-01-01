---
title: dropping an enum value is not implemented
description: Postgres can add a value to an enum, but not remove one. How to make a new type without it and move the columns over, and when to use a table.
message: dropping an enum value is not implemented | syntax error at or near "VALUE"
kind: migration
related: syntax-error-at-or-near, column-is-of-type-but-expression-is-of-type, type-modifier-is-not-allowed
---
**There is no way to remove a value from an enum. You make a new type without it and change the column to that type.** If the value may stay in the type, it is
enough to forbid it with a `CHECK`.

```sql setup
CREATE TYPE order_status AS ENUM ('open', 'paid', 'waiting');
CREATE TABLE orders (id integer PRIMARY KEY, status order_status NOT NULL DEFAULT 'open');
INSERT INTO orders VALUES (1, 'paid'), (2, 'waiting');
```

```sql fails
ALTER TYPE order_status DROP VALUE 'waiting';
```

Older versions do not even know the words, and call it a syntax error.

## Replace the type

First decide what the rows with the old value become. Then do the rest in one transaction. The default has to go for a moment, because it belongs to the old type:

```sql works
BEGIN;
UPDATE orders SET status = 'open' WHERE status = 'waiting';
ALTER TYPE order_status RENAME TO order_status_old;
CREATE TYPE order_status AS ENUM ('open', 'paid');
ALTER TABLE orders ALTER COLUMN status DROP DEFAULT;
ALTER TABLE orders ALTER COLUMN status TYPE order_status USING status::text::order_status;
ALTER TABLE orders ALTER COLUMN status SET DEFAULT 'open';
DROP TYPE order_status_old;
COMMIT;
SELECT id, status, pg_typeof(status) FROM orders ORDER BY id;
```

The change of the column writes the whole table anew, and nobody can read or write it until the `COMMIT`. On a big table, think twice. A view that uses
the column stops the change with an error, so drop it first and make it again afterwards. Look at functions that use the type too.

## Without a new type

This is quick, and an app that still sends the old value gets a clear error:

```sql works
ALTER TABLE orders ADD CONSTRAINT status_in_use CHECK (status::text <> 'waiting') NOT VALID;
ALTER TABLE orders VALIDATE CONSTRAINT status_in_use;
```

A value that only has the wrong name can be renamed. This does not touch the rows at all:

```sql works
ALTER TYPE order_status RENAME VALUE 'paid' TO 'done';
SELECT id, status FROM orders ORDER BY id;
```

If the list changes often, a small table with a foreign key is easier. There you can add and delete values like any other row.
