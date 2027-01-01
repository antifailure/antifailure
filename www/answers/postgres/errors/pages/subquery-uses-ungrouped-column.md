---
title: subquery uses ungrouped column "o.id" from outer query
description: The outer query groups its rows, and a subquery in SELECT asks for a column of a single row. How to use only the group key, or join instead.
message: subquery uses ungrouped column "%s.%s" from outer query
kind: query
related: must-appear-in-the-group-by-clause, aggregate-functions-are-not-allowed-in-where, invalid-reference-to-from-clause-entry
---
**The outer query makes one row out of many, and the subquery asks it for a column that is different in each of them.** In
the subquery, use only columns from `GROUP BY`. If you need the single rows, do the inner work before you group.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer);
CREATE TABLE items (order_id integer, price integer);
INSERT INTO orders VALUES (1, 7), (2, 7), (3, 8);
INSERT INTO items VALUES (1, 40), (1, 10), (2, 25), (3, 90);
```

What did each customer spend? The subquery adds up the items of one order, but a customer has several orders:

```sql fails
SELECT o.customer_id, (SELECT sum(price) FROM items WHERE order_id = o.id)
FROM orders o GROUP BY o.customer_id;
```

It is the same rule as for a plain column that must appear in `GROUP BY`. Only here the column is hidden one level deeper.

## Join and add up

```sql works
SELECT o.customer_id, sum(i.price)
FROM orders o JOIN items i ON i.order_id = o.id
GROUP BY o.customer_id ORDER BY o.customer_id;
```

An order without items is lost in this join. Use `LEFT JOIN` if the customer should still be in the list.

## Or use the group key inside

```sql works
SELECT o.customer_id,
  count(*) AS orders,
  (SELECT sum(price) FROM items JOIN orders ON orders.id = order_id WHERE orders.customer_id = o.customer_id) AS spent
FROM orders o GROUP BY o.customer_id ORDER BY o.customer_id;
```

This form is right when you count something else next to it. In a plain join, `count(*)` would count items and not
orders:

```sql works
SELECT o.customer_id, count(*) AS wrong, count(DISTINCT o.id) AS orders
FROM orders o JOIN items i ON i.order_id = o.id
GROUP BY o.customer_id ORDER BY o.customer_id;
```

Adding `o.id` to `GROUP BY` also stops the error, but then you get a row for each order and not for each customer.
