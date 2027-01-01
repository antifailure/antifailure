---
title: missing FROM-clause entry for table "customers"
description: The query uses a column of a table that is not in its FROM. Usually a join is missing, or an UPDATE or DELETE needs FROM or USING. With fixes.
message: missing FROM-clause entry for table "%s"
kind: query
related: invalid-reference-to-from-clause-entry, relation-does-not-exist, column-does-not-exist
---
**The query names a table in front of a column, but that table is not in `FROM`.** Join the table, or correct the name
in front of the dot. Postgres does not add a table by itself, even if the table exists.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text, blocked boolean);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, status text);
INSERT INTO customers VALUES (1, 'Ada', false), (2, 'Grace', true);
INSERT INTO orders VALUES (10, 1, 'open'), (11, 2, 'open');
```

```sql fails
SELECT orders.id, customers.name FROM orders;
```

```sql works
SELECT orders.id, customers.name
FROM orders
JOIN customers ON customers.id = orders.customer_id
ORDER BY orders.id;
```

## In an UPDATE or DELETE

MySQL lets you write a `JOIN` after `UPDATE`. In Postgres the second table goes into `FROM`, and for a delete into
`USING`:

```sql fails
UPDATE orders SET status = 'stopped' WHERE customers.id = orders.customer_id AND customers.blocked;
```

```sql works
UPDATE orders SET status = 'stopped'
FROM customers
WHERE customers.id = orders.customer_id AND customers.blocked;
```

```sql works
DELETE FROM orders USING customers
WHERE customers.id = orders.customer_id AND customers.blocked;
```

Do not repeat the table that you change in `FROM` or `USING`. It would be there twice, and without a condition between
the two, every row fits.

## A name from inside a subquery

A table inside brackets is not visible outside of them. Only the name after the brackets is:

```sql fails
SELECT customers.name FROM (SELECT name FROM customers WHERE NOT blocked) AS active;
```

```sql works
SELECT active.name FROM (SELECT name FROM customers WHERE NOT blocked) AS active;
```

## With "new" in a trigger

`new` is a variable of the trigger function. SQL that the function runs with `EXECUTE` does not know it:

```sql setup
CREATE TABLE log (order_id integer);
CREATE FUNCTION log_order() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE 'INSERT INTO log VALUES (new.id)';
  RETURN new;
END $$;
CREATE TRIGGER log_order BEFORE INSERT ON orders FOR EACH ROW EXECUTE FUNCTION log_order();
```

```sql fails
INSERT INTO orders VALUES (12, 1, 'open');
```

Hand the value over with `USING`:

```sql works
CREATE OR REPLACE FUNCTION log_order() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE 'INSERT INTO log VALUES ($1)' USING new.id;
  RETURN new;
END $$;
INSERT INTO orders VALUES (12, 1, 'open');
SELECT * FROM log;
```
