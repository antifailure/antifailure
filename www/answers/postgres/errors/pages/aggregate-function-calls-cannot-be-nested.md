---
title: aggregate function calls cannot be nested
description: An average of sums or a maximum of counts needs two steps. Do the inner one in a subquery. When a window function saves you the second level.
message: aggregate function calls cannot be nested
kind: query
related: aggregate-functions-are-not-allowed-in-where, aggregate-function-calls-cannot-contain-window-function-calls, must-appear-in-the-group-by-clause
---
**One `GROUP BY` can only make one step from rows to groups. `avg(sum(x))` needs two.** Do the first step in a subquery and
the second one around it.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer text, total integer);
INSERT INTO orders VALUES (1, 'Ada', 40), (2, 'Ada', 20), (3, 'Grace', 90), (4, 'Alan', 30);
```

What does a customer spend on average?

```sql fails
SELECT avg(sum(total)) FROM orders GROUP BY customer;
```

```sql works
SELECT avg(spent) FROM (
  SELECT customer, sum(total) AS spent FROM orders GROUP BY customer
) AS per_customer;
```

This is not the same as the average order, although both are "an average of orders". Say in words what one row of the
inner query stands for, and then see whether it is what you want:

```sql works
SELECT avg(total) FROM orders;
```

## Keep the groups in the result

If each customer should stay in the list with the highest sum next to it, use a window function around the aggregate.
That is allowed, because window functions run after the groups are made:

```sql works
SELECT customer, sum(total) AS spent, max(sum(total)) OVER () AS highest
FROM orders GROUP BY customer ORDER BY customer;
```

`OVER ()` is the whole difference. Without it, this is the error from above.

## Lists in lists

The same comes up with JSON, when a list of customers should hold a list of orders:

```sql fails
SELECT json_agg(json_build_object('name', customer, 'orders', json_agg(id))) FROM orders GROUP BY customer;
```

```sql works
SELECT json_agg(json_build_object('name', customer, 'orders', ids) ORDER BY customer)
FROM (SELECT customer, json_agg(id ORDER BY id) AS ids FROM orders GROUP BY customer) AS per_customer;
```

Each level of the JSON is one level of the query.
