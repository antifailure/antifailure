---
title: cannot ALTER TABLE "orders" because it has pending trigger events
description: The same transaction changed rows, and a deferred foreign key has not checked them yet. Let it check first, or split the migration.
message: cannot %s "%s" because it has pending trigger events
kind: migration
related: cannot-alter-table-because-it-is-being-used-by-active-queries, constraint-is-not-deferrable
---
**You changed rows and then the table in one transaction, and a check of those rows is still waiting for the
`COMMIT`.** Let it run now with `SET CONSTRAINTS ALL IMMEDIATE`, or put the two steps into two transactions.

The usual source is a foreign key that is `INITIALLY DEFERRED`. Some frameworks make all of theirs like that:

```sql setup
CREATE TABLE users (id integer PRIMARY KEY);
CREATE TABLE orders (
  id      integer PRIMARY KEY,
  user_id integer REFERENCES users DEFERRABLE INITIALLY DEFERRED,
  status  text
);
INSERT INTO users VALUES (1);
INSERT INTO orders VALUES (1, 1, 'open');
```

```sql fails
BEGIN;
UPDATE orders SET user_id = 1, status = 'new' WHERE status = 'open';
INSERT INTO orders VALUES (2, 1, 'new');
ALTER TABLE orders ALTER COLUMN status SET NOT NULL;
```

```sql setup
ROLLBACK;
```

## Run the checks now

```sql works
BEGIN;
INSERT INTO orders VALUES (2, 1, 'new');
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE orders ALTER COLUMN status SET NOT NULL;
COMMIT;
```

If one of the new rows is wrong, `SET CONSTRAINTS` is where it fails, with the foreign key error that would have come at the
`COMMIT`. That is a real problem in the data and not a reason to take the line out.

## Or split it

Fill the column in one migration and change the table in the next:

```sql works
UPDATE orders SET status = 'open' WHERE status = 'new';
ALTER TABLE orders ALTER COLUMN status SET DEFAULT 'open';
```

For a big table this is better anyway. In one transaction, the rows that you changed stay locked until the table
change is done.

## Why it depends on the data

The checks only wait if a row was added or its foreign key got another value. An update of `status` alone is no problem. On an empty table the `UPDATE` changes nothing, so there is nothing to wait for
and the migration goes through:

```sql works
BEGIN;
UPDATE orders SET user_id = 1 WHERE status = 'nothing has this';
ALTER TABLE orders ALTER COLUMN status DROP DEFAULT;
COMMIT;
```

That is how it passes on a test database and stops in production.
