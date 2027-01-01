---
title: subquery has too many columns
description: The subquery after IN returns more columns than stand before it. Usually SELECT * where one id is needed. With pairs, and with the trap of NOT IN.
message: subquery has too many columns | subquery has too few columns
kind: query
related: subquery-must-return-only-one-column, unequal-number-of-entries-in-row-expressions, op-any-all-requires-array-on-right-side
---
**`IN` compares one value with one column, and the subquery returns more. Select only the column that you compare with.** If
you want to compare two columns at once, put two in brackets on the left side as well.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text, city text);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, city text);
INSERT INTO customers VALUES (1, 'Ada', 'London'), (2, 'Grace', 'New York'), (3, 'Alan', 'London');
INSERT INTO orders VALUES (10, 1, 'London'), (11, 2, 'Boston'), (12, NULL, 'Paris');
```

```sql fails
SELECT name FROM customers WHERE id IN (SELECT * FROM orders);
```

```sql works
SELECT name FROM customers WHERE id IN (SELECT customer_id FROM orders);
```

It is easy to pick the wrong `id` here. `SELECT id FROM orders` would also run, and compare customers with order numbers.

## Two columns

Which customers have an order that goes to their own city?

```sql fails
SELECT name FROM customers WHERE (id, city) IN (SELECT customer_id FROM orders);
```

```sql works
SELECT name FROM customers WHERE (id, city) IN (SELECT customer_id, city FROM orders);
```

## NOT IN and an empty value

Order 12 has no customer. Now ask for the customers without an order:

```sql works
SELECT name FROM customers WHERE id NOT IN (SELECT customer_id FROM orders);
```

The answer is empty, although Alan has no order. With a `NULL` in the list, `NOT IN` can never be sure, so it lets nobody
through. `NOT EXISTS` does not have this problem:

```sql works
SELECT name FROM customers c WHERE NOT EXISTS (SELECT FROM orders o WHERE o.customer_id = c.id);
```

`EXISTS` does not look at the columns at all, so it can never give the error on this page.
