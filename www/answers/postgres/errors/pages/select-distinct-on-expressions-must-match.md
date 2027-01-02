---
title: SELECT DISTINCT ON expressions must match initial ORDER BY expressions
description: ORDER BY has to start with the columns from DISTINCT ON. How to keep the right row and still show the result in another order.
message: SELECT DISTINCT ON expressions must match initial ORDER BY expressions
kind: query
related: for-select-distinct-order-by-expressions, must-appear-in-the-group-by-clause, window-functions-are-not-allowed-in-where
---
**`DISTINCT ON (customer)` keeps the first row of each customer, so the rows have to be sorted by customer first.** Start
`ORDER BY` with the same column. If the result should have another order, sort again in a query around it.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer text, ordered_on date);
INSERT INTO orders VALUES (1, 'Ada', '2026-01-10'), (2, 'Grace', '2026-04-11'), (3, 'Ada', '2026-03-12'), (4, 'Alan', '2026-05-01');
```

The newest order of each customer, newest first:

```sql fails
SELECT DISTINCT ON (customer) * FROM orders ORDER BY ordered_on DESC;
```

First choose which order to keep for each customer. Sort by customer, then by date with the newest first:

```sql works
SELECT DISTINCT ON (customer) * FROM orders ORDER BY customer, ordered_on DESC;
```

Ada comes first by name, but Alan placed the most recent order. Sort the remaining rows by date in the outer query:

```sql works
SELECT * FROM (
  SELECT DISTINCT ON (customer) * FROM orders ORDER BY customer, ordered_on DESC
) AS newest
ORDER BY ordered_on DESC;
```

## Without ORDER BY there is no error

That is worse than the error. Postgres then keeps any row of each customer, and it can be another one after an update or
with more data. If you see `DISTINCT ON` without `ORDER BY`, it is most likely a bug.

## A NULL comes first

With `DESC`, empty values are at the top. A customer with an order that has no date yet would get that one:

```sql works
INSERT INTO orders VALUES (5, 'Ada', NULL);
SELECT DISTINCT ON (customer) * FROM orders ORDER BY customer, ordered_on DESC NULLS LAST;
```

`NULLS LAST` keeps order 3 for Ada.

An index on `(customer, ordered_on DESC NULLS LAST)` has the rows in the right order already. Write `NULLS LAST` in both places or in none. For few customers with very many orders
each, a `LATERAL` join with `LIMIT 1` for each customer can read much less.
