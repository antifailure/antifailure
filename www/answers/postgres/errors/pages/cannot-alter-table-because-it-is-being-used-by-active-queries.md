---
title: cannot ALTER TABLE "orders" because it is being used by active queries in this session
description: Your own session still reads the table, through a loop or an open cursor. How to finish reading before you change it.
message: cannot %s "%s" because it is being used by active queries in this session
kind: migration
related: cannot-alter-table-because-it-has-pending-trigger-events, canceling-statement-due-to-lock-timeout
---
**It is not another user. Your own session still reads this table, so it cannot be changed under the running query.** Finish
the loop or close the cursor first, and change the table after that.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
INSERT INTO orders VALUES (1, 20), (2, 35);
```

A loop over a query keeps that query open until the last row:

```sql fails
DO $$
DECLARE one record;
BEGIN
  FOR one IN SELECT * FROM orders LOOP
    ALTER TABLE orders ADD COLUMN IF NOT EXISTS note text;
  END LOOP;
END $$;
```

Take the change out of the loop, or read everything into an array first:

```sql works
DO $$
DECLARE all_ids integer[]; one integer;
BEGIN
  SELECT array_agg(id) INTO all_ids FROM orders;
  ALTER TABLE orders ADD COLUMN IF NOT EXISTS note text;
  FOREACH one IN ARRAY all_ids LOOP
    UPDATE orders SET note = 'order ' || one WHERE id = one;
  END LOOP;
END $$;
SELECT * FROM orders ORDER BY id;
```

## An open cursor

```sql fails
BEGIN;
DECLARE read_orders CURSOR FOR SELECT * FROM orders;
FETCH 1 FROM read_orders;
DROP TABLE orders;
```

```sql setup
ROLLBACK;
```

```sql works
BEGIN;
DECLARE read_orders CURSOR FOR SELECT * FROM orders;
FETCH 1 FROM read_orders;
CLOSE read_orders;
DROP TABLE orders;
ROLLBACK;
```

In an app you may not see the cursor. A library that reads a big answer in pieces opens one, and it stays open when your code
stops in the middle. Read to the end or close it before the next statement.

## In a trigger

A trigger cannot change the structure of the table it belongs to, because the statement that fired it is still running:

```sql setup
CREATE FUNCTION add_note() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  ALTER TABLE orders ADD COLUMN IF NOT EXISTS extra text;
  RETURN NEW;
END $$;
CREATE TRIGGER add_note BEFORE INSERT ON orders FOR EACH ROW EXECUTE FUNCTION add_note();
```

```sql fails
INSERT INTO orders VALUES (3, 50);
```

There is no way to make that work. Drop the trigger, and change the table from a migration instead:

```sql works
DROP TRIGGER add_note ON orders;
ALTER TABLE orders ADD COLUMN extra text;
INSERT INTO orders VALUES (3, 50);
```

If another session is in your way, you do not get this message. Then your statement waits, or it ends with
[canceling statement due to lock timeout](/answers/postgres/errors/canceling-statement-due-to-lock-timeout).
