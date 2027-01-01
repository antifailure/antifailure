---
title: both default and identity specified for column "id" of table "users"
description: An identity column has its own counter, so it cannot have a default or be serial as well. Which one to keep, and how to change an old serial column.
message: both default and identity specified for column "%s" of table "%s" | multiple default values specified for column "%s" of table "%s"
kind: migration
related: cannot-insert-a-non-default-value, cannot-use-column-reference-in-default-expression, duplicate-key-value-violates-unique-constraint
---
**The column gets its value from two sources, and it can only have one.** For a number that counts up, keep `GENERATED ... AS IDENTITY` and remove `serial` or the
`DEFAULT`.

```sql fails
CREATE TABLE users (id serial GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text);
```

`serial` is no real type. It is short for an `integer` with a default that takes the next number of a sequence. So there is a default here, even if you do not see the word.

```sql works
CREATE TABLE users (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text);
```

## Two defaults

```sql fails
CREATE TABLE orders (id serial DEFAULT 1 PRIMARY KEY, total integer);
```

```sql works
CREATE TABLE orders (id serial PRIMARY KEY, total integer);
INSERT INTO orders (total) VALUES (40), (25);
```

## From serial to identity

An identity column is the newer way. Its counter belongs to the column, and with `ALWAYS` a normal `INSERT` cannot bring a number of its own by accident. To change an old table, the
default has to go first:

```sql works
BEGIN;
ALTER TABLE orders ALTER COLUMN id DROP DEFAULT;
DROP SEQUENCE orders_id_seq;
ALTER TABLE orders ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY;
SELECT setval(pg_get_serial_sequence('orders', 'id'), (SELECT max(id) FROM orders));
COMMIT;
INSERT INTO orders (total) VALUES (90) RETURNING id;
```

The `setval` is important. The new counter starts at 1, and without this line the next insert would meet a number that is taken. None of these steps writes the table anew, but the table is locked until the `COMMIT`.

## In a migration tool

A model that says "integer, primary key, counts up" and also has a default gives this error. In most tools, the setting for counting up already contains the default, so remove the
other one.
