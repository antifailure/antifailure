---
title: insert or update on table "orders" violates foreign key constraint "orders_user_id_fkey"
description: The row points at another row that does not exist, or is not visible yet. How to read the details, load data in any order and find orphans.
message: insert or update on table "%s" violates foreign key constraint "%s"
kind: data
related: update-or-delete-violates-foreign-key-constraint, violates-check-constraint, duplicate-key-value-violates-unique-constraint
---
**The new row points at a row that is not there. `DETAIL` names the value and the table where it is missing.** Insert the other row
first, or find out where your app got the number from.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer REFERENCES users);
INSERT INTO users VALUES (1, 'Ada');
```

```sql fails
INSERT INTO orders VALUES (10, 2);
```

A `0` or an empty text in the details means that the app sent a filler where it had nothing. If an order without a user is
allowed, send `null`. A foreign key does not check it:

```sql works
INSERT INTO orders VALUES (11, NULL);
```

## The other row is there, but not committed

One session has added the user and not finished its transaction:

```sql works b
BEGIN;
INSERT INTO users VALUES (2, 'Grace');
```

Another connection cannot see that row yet, so it does not count:

```sql fails
INSERT INTO orders VALUES (12, 2);
```

```sql works b
COMMIT;
```

```sql works
INSERT INTO orders VALUES (12, 2);
```

This happens when an app takes a second connection from its pool in the middle of a transaction, or when a job starts
before the request that made it is done.

## Load data in any order

Two tables that point at each other, or an import in the wrong order, can wait with the check until the end:

```sql works
ALTER TABLE orders ALTER CONSTRAINT orders_user_id_fkey DEFERRABLE;
BEGIN;
SET CONSTRAINTS orders_user_id_fkey DEFERRED;
INSERT INTO orders VALUES (13, 3);
INSERT INTO users VALUES (3, 'Alan');
COMMIT;
```

## When you add the constraint

`ALTER TABLE` gives the same message if old rows point at nothing. Then list all of them, not only the one in the details:

```sql works
SELECT o.* FROM orders o LEFT JOIN users u ON u.id = o.user_id
WHERE o.user_id IS NOT NULL AND u.id IS NULL;
```

[How to add a foreign key while the app is running](/answers/postgres/add-foreign-key).
