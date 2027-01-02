---
title: column "orders.total" must appear in the GROUP BY clause or be used in an aggregate function
description: One group has many rows, and Postgres does not know which value of the column to show. How to say it, and how to get the newest row per group.
message: column "%s.%s" must appear in the GROUP BY clause or be used in an aggregate function
kind: query
related: aggregate-functions-are-not-allowed-in-where, subquery-uses-ungrouped-column, select-distinct-on-expressions-must-match
---
**Each group is one row in the result but has many rows in the table, and you did not say which value of this column to
show.** Use `max`, `min` or another aggregate, or group by the column too. If you want a whole row per group, use
`DISTINCT ON`.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, total integer, ordered_on date);
INSERT INTO customers VALUES (1, 'Ada'), (2, 'Grace');
INSERT INTO orders VALUES (10, 1, 40, '2026-01-10'), (11, 1, 25, '2026-03-02'), (12, 2, 90, '2026-02-11');
```

```sql fails
SELECT customer_id, total, max(ordered_on) FROM orders GROUP BY customer_id;
```

Customer 1 has two totals, 40 and 25. MySQL picks one of them when `ONLY_FULL_GROUP_BY` is off, and it does not have to be the
one from the newest order.

## If you want a sum or a highest value

```sql works
SELECT customer_id, sum(total), max(ordered_on) FROM orders GROUP BY customer_id ORDER BY customer_id;
```

Customer 1 spent 65 across both orders. That is not the amount on the last order.

## If you want the newest order

```sql works
SELECT DISTINCT ON (customer_id) customer_id, total, ordered_on
FROM orders
ORDER BY customer_id, ordered_on DESC;
```

This keeps the first row of each customer in the order that you give. All its values belong to the same order.

## A common wrong fix

Adding the column to `GROUP BY` until the error goes away changes the question. Now you get a row for each total, and
the customer is there twice:

```sql works
SELECT customer_id, total, max(ordered_on) FROM orders GROUP BY customer_id, total ORDER BY customer_id, total;
```

## Why it sometimes works without

If you group by the primary key, all other columns of that table are allowed, because each group has only one row of it:

```sql works
SELECT c.id, c.name, count(o.id) FROM customers c JOIN orders o ON o.customer_id = c.id GROUP BY c.id ORDER BY c.id;
```

A unique column is not enough for this. It must be the primary key. If a restore or a migration loses that key, such
queries stop working with this message.
