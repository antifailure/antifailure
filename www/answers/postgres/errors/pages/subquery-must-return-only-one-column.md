---
title: subquery must return only one column
description: A subquery that stands for a single value has two or more columns. Take one, or use LATERAL, JSON or a row to get several at once.
message: subquery must return only one column
kind: query
related: subquery-has-too-many-columns, invalid-reference-to-from-clause-entry, column-is-of-type-but-expression-is-of-type
---
**In a place for one value, the subquery may have only one column.** Write that column instead of `*`. If you want more than
one column from the subquery, move it to `FROM` with `LATERAL`.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, total integer);
INSERT INTO customers VALUES (1, 'Ada'), (2, 'Grace');
INSERT INTO orders VALUES (10, 1, 40), (11, 1, 25);
```

```sql fails
SELECT name, (SELECT * FROM orders WHERE customer_id = c.id ORDER BY id DESC LIMIT 1) FROM customers c;
```

```sql works
SELECT name, (SELECT total FROM orders WHERE customer_id = c.id ORDER BY id DESC LIMIT 1) AS last_total
FROM customers c ORDER BY id;
```

Grace has no order, and still she is in the list. A subquery that finds nothing gives `NULL`.

## Two values from the same row

Two subqueries would look for the same order twice. One `LATERAL` join finds it once:

```sql works
SELECT c.name, last_order.id, last_order.total
FROM customers c
LEFT JOIN LATERAL (SELECT id, total FROM orders WHERE customer_id = c.id ORDER BY id DESC LIMIT 1) AS last_order ON true
ORDER BY c.id;
```

## The whole row as one value

For an API it can be handy to have the row as JSON. Then it is one column:

```sql works
SELECT name, (SELECT to_json(o) FROM orders o WHERE customer_id = c.id ORDER BY id DESC LIMIT 1) AS last_order
FROM customers c ORDER BY id;
```

## One column is not one row

The next error is often `more than one row returned by a subquery used as an expression`. It is about rows, not about
columns, and it depends on the data. A query without `LIMIT 1` can run for months, until one customer has a second order.
If there can be only one, a unique index makes sure of it. If there can be more, say which one you want.
