---
title: column "customer_id" specified in USING clause does not exist in left table
description: USING needs the same column name on both sides, and one table calls it something else. Use ON. Also what happens with three tables and one name.
message: column "%s" specified in USING clause does not exist in left table | column "%s" specified in USING clause does not exist in right table | common column name "%s" appears more than once in left table
kind: query
related: column-reference-is-ambiguous, column-does-not-exist, full-join-is-only-supported-with
---
**`USING (customer_id)` only works if both tables have a column with exactly this name.** The message says which side does not. Write the condition with `ON` and name both columns.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer);
CREATE TABLE payments (id integer PRIMARY KEY, customer_id integer, order_id integer);
INSERT INTO customers VALUES (1, 'Ada');
INSERT INTO orders VALUES (10, 1);
INSERT INTO payments VALUES (100, 1, 10);
```

```sql fails
SELECT name, orders.id FROM customers JOIN orders USING (customer_id);
```

`customers` is the left table, because it stands before `JOIN`. There the column is called `id`.

```sql works
SELECT name, orders.id FROM customers JOIN orders ON orders.customer_id = customers.id;
```

`USING (id)` would run here as well, and be wrong. It would compare the number of the customer with the number of the order.

## With a third table

Everything before the last `JOIN` counts as the left table. If two tables in it have the column, Postgres does not know which one you mean:

```sql fails
SELECT * FROM customers
JOIN orders ON orders.customer_id = customers.id
JOIN payments ON payments.order_id = orders.id
JOIN (SELECT 1 AS customer_id, 'gold' AS level) AS levels USING (customer_id);
```

```sql works
SELECT customers.name, payments.id AS payment, levels.level FROM customers
JOIN orders ON orders.customer_id = customers.id
JOIN payments ON payments.order_id = orders.id
JOIN (SELECT 1 AS customer_id, 'gold' AS level) AS levels ON levels.customer_id = orders.customer_id;
```

This can also hit a query that has worked for years, on the day when a migration adds the column to another table of the query.

## What USING does better

After `USING`, the column is in the result once, and you can write it without a table in front. With `ON` it is there twice:

```sql works
SELECT * FROM orders JOIN payments USING (customer_id);
```

`NATURAL JOIN` goes one step further and takes all names that are equal. Then even a new `created_at` in both tables changes the result, without any error. Leave it alone.
