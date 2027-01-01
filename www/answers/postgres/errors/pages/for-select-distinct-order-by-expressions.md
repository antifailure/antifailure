---
title: for SELECT DISTINCT, ORDER BY expressions must appear in select list
description: You sort by a column that DISTINCT has removed. Often the DISTINCT only hides a join that makes rows double. How to sort, and how to do without.
message: for SELECT DISTINCT, ORDER BY expressions must appear in select list
kind: query
related: select-distinct-on-expressions-must-match, in-an-aggregate-with-distinct-order-by, must-appear-in-the-group-by-clause
---
**`DISTINCT` turns several rows into one, and you sort by a column that can be different in each of them.** Add the column
to the list, or use `GROUP BY` and say which value counts. If `DISTINCT` is only there because of a join, use `EXISTS`.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text, joined date);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, ordered_on date);
INSERT INTO customers VALUES (1, 'Ada', '2025-01-01'), (2, 'Grace', '2025-02-01'), (3, 'Alan', '2025-03-01');
INSERT INTO orders VALUES (10, 1, '2026-01-10'), (11, 2, '2026-02-11'), (12, 1, '2026-03-12');
```

## Customers, the last buyer first

```sql fails
SELECT DISTINCT c.name FROM customers c JOIN orders o ON o.customer_id = c.id ORDER BY o.ordered_on DESC;
```

Ada bought before Grace and after her. Say which of the two dates you mean:

```sql works
SELECT c.name FROM customers c JOIN orders o ON o.customer_id = c.id
GROUP BY c.id ORDER BY max(o.ordered_on) DESC;
```

## The usual wrong fix

If you just add the date to the list, the error is gone, and Ada is there twice:

```sql works
SELECT DISTINCT c.name, o.ordered_on FROM customers c JOIN orders o ON o.customer_id = c.id ORDER BY o.ordered_on DESC;
```

## When you only want to know whether there is an order

ORMs often write `DISTINCT` because a join gives a customer as many rows as there are orders. Without the join there is
nothing to remove, and you can sort as you like:

```sql works
SELECT c.name FROM customers c
WHERE EXISTS (SELECT 1 FROM orders o WHERE o.customer_id = c.id)
ORDER BY c.joined;
```

## The same expression, written in another way

Postgres compares the expressions as they are written. If you select `lower(name)` and sort by `name`, that is not the same:

```sql fails
SELECT DISTINCT lower(name) FROM customers ORDER BY name;
```

```sql works
SELECT DISTINCT lower(name) AS name FROM customers ORDER BY name;
```

Now `name` in `ORDER BY` means the new column.
