---
title: aggregate function calls cannot contain window function calls
description: A sum over a lag or a row_number needs a subquery, because window functions run after the aggregates. An example with the time between two orders.
message: aggregate function calls cannot contain window function calls | window function calls cannot be nested
kind: query
related: aggregate-function-calls-cannot-be-nested, window-functions-are-not-allowed-in-where, window-function-requires-an-over-clause
---
**Aggregates run first and window functions later, so an aggregate cannot use the result of a window function in the same
query.** Work out the window function in a subquery, and add up around it. Two window functions inside each other need the
same.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer text, ordered_on date);
INSERT INTO orders VALUES
  (1, 'Ada', '2026-01-01'), (2, 'Ada', '2026-01-11'), (3, 'Ada', '2026-01-31'), (4, 'Grace', '2026-02-01');
```

How many days pass between two orders of a customer, on average? `lag` finds the order before:

```sql fails
SELECT customer, avg(ordered_on - lag(ordered_on) OVER (PARTITION BY customer ORDER BY ordered_on))
FROM orders GROUP BY customer;
```

```sql works
SELECT customer, avg(days) FROM (
  SELECT customer, ordered_on - lag(ordered_on) OVER (PARTITION BY customer ORDER BY ordered_on) AS days
  FROM orders
) AS gaps
GROUP BY customer ORDER BY customer;
```

Grace has only one order. `lag` gives `NULL` for a first row, and `avg` leaves `NULL` out, so her average is empty and
not zero.

## Window functions inside each other

To cut a history into visits, you mark each row that starts a new one and then count the marks. In one step it fails:

```sql fails
SELECT id, sum(CASE WHEN ordered_on - lag(ordered_on) OVER (ORDER BY ordered_on) > 15 THEN 1 ELSE 0 END)
  OVER (ORDER BY ordered_on) AS visit
FROM orders WHERE customer = 'Ada';
```

```sql works
WITH marked AS (
  SELECT id, ordered_on, ordered_on - lag(ordered_on) OVER (ORDER BY ordered_on) > 15 AS starts
  FROM orders WHERE customer = 'Ada'
)
SELECT id, count(*) FILTER (WHERE starts) OVER (ORDER BY ordered_on) AS visit FROM marked ORDER BY id;
```

The other way round is allowed. A window function may use an aggregate, as in `rank() OVER (ORDER BY sum(total))`.
