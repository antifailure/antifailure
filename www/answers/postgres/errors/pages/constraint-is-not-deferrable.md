---
title: constraint "orders_user_id_fkey" is not deferrable
description: SET CONSTRAINTS DEFERRED only works for rules that were made DEFERRABLE. How to change a foreign key, and what to do for a unique rule.
message: constraint "%s" is not deferrable
kind: migration
related: cannot-alter-table-because-it-has-pending-trigger-events, cannot-use-a-deferrable-unique-constraint
---
**You want the rule to be checked at the `COMMIT`, but it was not made for that.** For a foreign key, one `ALTER CONSTRAINT` is enough. A `UNIQUE` or primary key has to be made again. Often a better order of the statements needs neither.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer REFERENCES users);
```

```sql fails
BEGIN;
SET CONSTRAINTS orders_user_id_fkey DEFERRED;
```

```sql setup
ROLLBACK;
```

```sql works
ALTER TABLE orders ALTER CONSTRAINT orders_user_id_fkey DEFERRABLE INITIALLY IMMEDIATE;
```

`INITIALLY IMMEDIATE` keeps the normal check for everybody else. Only a transaction that asks for it gets the late one. Now the order may come before its user:

```sql works
BEGIN;
SET CONSTRAINTS orders_user_id_fkey DEFERRED;
INSERT INTO orders VALUES (1, 1);
INSERT INTO users VALUES (1, 'Ada');
COMMIT;
```

## ALL says nothing

```sql works
BEGIN;
SET CONSTRAINTS ALL DEFERRED;
COMMIT;
```

This skips the rules that cannot be deferred, such as the primary keys here, and there is no message. An insert can then fail although you believe that the check is off. So name the rule while you look for the problem. This shows what each one can do:

```sql works
SELECT conname, condeferrable, condeferred FROM pg_constraint
WHERE conrelid = 'orders'::regclass AND contype IN ('p', 'f') ORDER BY conname;
```

## A unique rule

To swap two values, a `UNIQUE` has to be checked at the end of the statement. It cannot be altered, so replace it:

```sql setup
CREATE TABLE songs (id integer PRIMARY KEY, position integer CONSTRAINT one_place UNIQUE);
INSERT INTO songs VALUES (1, 1), (2, 2);
```

```sql works
ALTER TABLE songs
  DROP CONSTRAINT one_place,
  ADD CONSTRAINT one_place UNIQUE (position) DEFERRABLE INITIALLY IMMEDIATE;
UPDATE songs SET position = 3 - position;
SELECT * FROM songs ORDER BY id;
```

This builds the index again and locks the table for that time. Afterwards no foreign key can point at this column, and `ON CONFLICT (position)` no longer works.

`CHECK` and `NOT NULL` can never wait. They look only at one row, so there is nothing to wait for.
