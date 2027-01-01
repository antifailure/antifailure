---
title: unsafe use of new value "refunded" of enum type order_status
description: A new enum value cannot be used in the transaction that added it. Why migration tools run into this, and how to split the migration.
message: unsafe use of new value "%s" of enum type %s
kind: migration
related: invalid-input-value-for-enum, current-transaction-is-aborted
---
**You added a value to an enum and used it before the transaction was committed.** Commit after `ADD VALUE`, and use the
value in the next transaction. In a migration tool that means two migrations.

```sql setup
CREATE TYPE order_status AS ENUM ('open', 'paid');
CREATE TABLE orders (id integer PRIMARY KEY, status order_status);
INSERT INTO orders VALUES (1, 'paid');
```

```sql fails
BEGIN;
ALTER TYPE order_status ADD VALUE 'refunded';
UPDATE orders SET status = 'refunded' WHERE id = 1;
```

You may not see the `BEGIN` in your own files. Many migration tools wrap each file in a transaction by themselves.

```sql works
ROLLBACK;
```

The rollback took the new value away as well, so start from the beginning:

```sql works
ALTER TYPE order_status ADD VALUE 'refunded';
UPDATE orders SET status = 'refunded' WHERE id = 1;
SELECT * FROM orders;
```

## It is not only updates

A new default, a check or an index with the word in it needs the value too, and fails in the same way:

```sql fails
BEGIN;
ALTER TYPE order_status ADD VALUE 'lost';
ALTER TABLE orders ALTER COLUMN status SET DEFAULT 'lost';
```

```sql works
ROLLBACK;
```

## The exception

From Postgres 17 on, a new value can be used at once if the type itself was made in the same transaction. Nobody else
can have seen the type yet:

```sql works from=17
BEGIN;
CREATE TYPE priority AS ENUM ('low');
ALTER TYPE priority ADD VALUE 'high';
CREATE TABLE tasks (id integer, priority priority DEFAULT 'high');
COMMIT;
```

Postgres 15 and 16 refuse even that:

```sql fails to=16
BEGIN;
CREATE TYPE priority AS ENUM ('low');
ALTER TYPE priority ADD VALUE 'high';
CREATE TABLE tasks (id integer, priority priority DEFAULT 'high');
```

So a set of migrations can pass on an empty test database, where a tool runs them all in one transaction, and stop on
a database where the type exists already.
