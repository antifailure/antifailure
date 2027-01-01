---
title: column reference "id" is ambiguous
description: Two tables in the query have a column with this name, or a variable in a function has the name of a column. How to say which one you mean.
message: column reference "%s" is ambiguous
kind: query
related: invalid-reference-to-from-clause-entry, must-appear-in-the-group-by-clause, for-select-distinct-order-by-expressions
---
**More than one thing in the query has this name, and Postgres does not guess.** Put the table in front, as in
`orders.id`. In a PL/pgSQL function, a variable or a result column may have the same name as a table column.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text, created_at date);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, created_at date);
INSERT INTO customers VALUES (1, 'Ada', '2025-12-01');
INSERT INTO orders VALUES (10, 1, '2026-01-10');
```

## Two tables

```sql fails
SELECT id, name FROM orders JOIN customers ON customers.id = customer_id;
```

```sql works
SELECT orders.id, name FROM orders JOIN customers ON customers.id = customer_id;
```

`name` works without a table today, because only one table has it. The day a migration adds `name` to `orders`, this
query breaks. In a query with a join, put the table in front of every column.

## After ON CONFLICT

Here the old row and the new one have the same columns:

```sql setup
CREATE TABLE visits (page text PRIMARY KEY, count integer);
INSERT INTO visits VALUES ('/', 1);
```

```sql fails
INSERT INTO visits VALUES ('/', 1) ON CONFLICT (page) DO UPDATE SET count = count + 1;
```

The name of the table means the old row, and `excluded` means the one that you tried to add:

```sql works
INSERT INTO visits VALUES ('/', 1) ON CONFLICT (page) DO UPDATE SET count = visits.count + excluded.count;
SELECT * FROM visits;
```

## In a function

The names after `RETURNS TABLE` are variables in the function, and that is easy to miss:

```sql setup
CREATE FUNCTION orders_of(customer integer) RETURNS TABLE (id integer, created_at date) LANGUAGE plpgsql AS $$
BEGIN
  RETURN QUERY SELECT id, created_at FROM orders WHERE customer_id = customer;
END $$;
```

```sql fails
SELECT * FROM orders_of(1);
```

Creating the function gave no error. The name is only looked up when it runs, so test functions by calling them.

```sql works
CREATE OR REPLACE FUNCTION orders_of(customer integer) RETURNS TABLE (id integer, created_at date) LANGUAGE plpgsql AS $$
BEGIN
  RETURN QUERY SELECT o.id, o.created_at FROM orders o WHERE o.customer_id = customer;
END $$;
SELECT * FROM orders_of(1);
```
