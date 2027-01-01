---
title: FOR UPDATE cannot be applied to the nullable side of an outer join
description: With LEFT JOIN, some rows of the second table are not there, and a row that is missing cannot be locked. Use FOR UPDATE OF with the first table.
message: %s cannot be applied to the nullable side of an outer join
kind: query
related: for-update-is-not-allowed-with, relation-in-for-update-clause-not-found, deadlock-detected
---
**`FOR UPDATE` without a table wants to lock the rows of all tables, and with a `LEFT JOIN` the second table may have none.** Name the table that you want
to lock: `FOR UPDATE OF orders`.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, status text);
INSERT INTO customers VALUES (1, 'Ada');
INSERT INTO orders VALUES (10, 1, 'open'), (11, NULL, 'open');
```

```sql fails
SELECT o.id, c.name FROM orders o LEFT JOIN customers c ON c.id = o.customer_id
WHERE o.status = 'open' FOR UPDATE;
```

```sql works
SELECT o.id, c.name FROM orders o LEFT JOIN customers c ON c.id = o.customer_id
WHERE o.status = 'open' ORDER BY o.id FOR UPDATE OF o;
```

In most cases you only want to change the orders anyway. A lock on the customer as well would make other sessions wait for no reason.

## If you do need both

An inner join has no missing rows, so there it is allowed. Order 11, which has no customer, is then not in the result and not locked:

```sql works
SELECT o.id, c.name FROM orders o JOIN customers c ON c.id = o.customer_id
WHERE o.status = 'open' FOR UPDATE;
```

Or lock the second table in a statement of its own, in the same transaction:

```sql works
BEGIN;
SELECT id, customer_id FROM orders WHERE status = 'open' ORDER BY id FOR UPDATE;
SELECT id, name FROM customers WHERE id = 1 FOR UPDATE;
COMMIT;
```

Use the same order of tables everywhere, or two sessions can block each other.

## Why it comes from an ORM

You ask for a list of orders "with their customer" and "with a lock". The ORM loads the customer with a `LEFT JOIN`, because the column may be empty,
and adds `FOR UPDATE` at the end. Look for an option that names the table to lock, often called `of`. Loading the customer in a second query
helps too.

A `WHERE` on the second table can make the error disappear. `WHERE c.name = 'Ada'` can never be true for a missing row, so Postgres turns the
outer join into an inner one:

```sql works
SELECT o.id, c.name FROM orders o LEFT JOIN customers c ON c.id = o.customer_id
WHERE c.name = 'Ada' FOR UPDATE;
```
