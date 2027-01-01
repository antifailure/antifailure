---
title: window functions are not allowed in WHERE
description: row_number, rank and lag get their value after WHERE and HAVING are done. Put the query into a subquery and filter outside. With the usual patterns.
message: window functions are not allowed in %s
kind: query
related: aggregate-functions-are-not-allowed-in-where, window-function-requires-an-over-clause, select-distinct-on-expressions-must-match
---
**Window functions such as `row_number()` are worked out after `WHERE`, `GROUP BY` and `HAVING`, so those cannot use
them.** Work out the number in a subquery, and filter in the query around it.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer text, total integer);
INSERT INTO orders VALUES (1, 'Ada', 40), (2, 'Ada', 25), (3, 'Ada', 70), (4, 'Grace', 90), (5, 'Grace', 15);
```

## The two highest per customer

```sql fails
SELECT * FROM orders
WHERE row_number() OVER (PARTITION BY customer ORDER BY total DESC) <= 2;
```

```sql works
SELECT id, customer, total
FROM (
  SELECT *, row_number() OVER (PARTITION BY customer ORDER BY total DESC) AS place
  FROM orders
) AS ranked
WHERE place <= 2
ORDER BY customer, place;
```

Some other databases have `QUALIFY` for this. Postgres does not, so the extra level is the normal way.

`row_number` gives equal totals different places. With `rank`, two equal ones share a place, and you may get more than two
rows.

## Do not move the other conditions along

A condition in the inner query changes which rows are counted. One in the outer query does not:

```sql works
SELECT customer, place FROM (
  SELECT *, row_number() OVER (PARTITION BY customer ORDER BY total DESC) AS place FROM orders
) AS ranked
WHERE total < 50 ORDER BY customer, place;
```

Order 1 is Ada's second, because the subquery saw all three. With `total < 50` inside it would be her first.

## In an UPDATE

To number the rows of a table, the same step is needed:

```sql fails
UPDATE orders SET total = row_number() OVER (ORDER BY id);
```

```sql works
UPDATE orders SET total = numbered.n
FROM (SELECT id, row_number() OVER (ORDER BY id) AS n FROM orders) AS numbered
WHERE numbered.id = orders.id;
SELECT id, total FROM orders ORDER BY id;
```

`ORDER BY` is the exception. It runs late enough, so a window function is allowed there.
