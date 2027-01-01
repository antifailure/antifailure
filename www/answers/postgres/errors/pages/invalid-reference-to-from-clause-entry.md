---
title: invalid reference to FROM-clause entry for table "orders"
description: The table is in the query, but this part cannot see it. Either it has a short name now, or a comma and a JOIN are mixed. How to repair both.
message: invalid reference to FROM-clause entry for table "%s"
kind: query
related: missing-from-clause-entry-for-table, column-reference-is-ambiguous, table-name-specified-more-than-once
---
**The table is in the query, but it cannot be used at this place under this name.** If you gave it a short name, use
that one. If your `FROM` has both a comma and a `JOIN`, write all of it with `JOIN`.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, product_id integer);
CREATE TABLE products (id integer PRIMARY KEY, title text);
INSERT INTO customers VALUES (1, 'Ada');
INSERT INTO products VALUES (5, 'Lamp');
INSERT INTO orders VALUES (10, 1, 5);
```

## A short name replaces the long one

```sql fails
SELECT orders.id FROM orders o WHERE o.customer_id = 1;
```

```sql works
SELECT o.id FROM orders o WHERE o.customer_id = 1;
```

Once there is an `o`, the name `orders` is gone for the rest of the query. This often happens when somebody adds short
names to an old query and misses one place.

## A comma and a JOIN together

```sql fails
SELECT o.id, c.name, p.title
FROM orders o, customers c
JOIN products p ON p.id = o.product_id
WHERE c.id = o.customer_id;
```

`o` is there, and still the join cannot see it. `JOIN` binds tighter than the comma, so Postgres first joins
`customers` with `products`, and `orders` is not a part of that. With joins only, the order is clear:

```sql works
SELECT o.id, c.name, p.title
FROM orders o
JOIN customers c ON c.id = o.customer_id
JOIN products p ON p.id = o.product_id;
```

## A subquery in FROM

A subquery cannot see the tables next to it. With `LATERAL` it can, and it then works as if it ran once for each of their rows:

```sql fails
SELECT c.name, last_order.id
FROM customers c, (SELECT id FROM orders WHERE customer_id = c.id ORDER BY id DESC LIMIT 1) AS last_order;
```

```sql works
SELECT c.name, last_order.id
FROM customers c, LATERAL (SELECT id FROM orders WHERE customer_id = c.id ORDER BY id DESC LIMIT 1) AS last_order;
```

This leaves out customers without an order. To keep them, write `LEFT JOIN LATERAL (...) ON true`.
