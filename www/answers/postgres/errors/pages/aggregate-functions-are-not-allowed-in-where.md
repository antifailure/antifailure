---
title: aggregate functions are not allowed in WHERE
description: WHERE looks at single rows, before anything is counted or added up. Use HAVING for the groups, or a subquery to compare with an average or maximum.
message: aggregate functions are not allowed in %s
kind: query
related: must-appear-in-the-group-by-clause, window-functions-are-not-allowed-in-where, subquery-uses-ungrouped-column
---
**`WHERE` decides about one row at a time, before anything is counted or added up. So `count`, `sum`, `max` and the like
have no value there yet.** For a condition on a group, use `HAVING`. To compare a row with the maximum, use a subquery.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer text, total integer);
INSERT INTO orders VALUES (1, 'Ada', 40), (2, 'Ada', 25), (3, 'Grace', 90), (4, 'Alan', 10);
```

## A condition on the group

```sql fails
SELECT customer, sum(total) FROM orders WHERE sum(total) > 50 GROUP BY customer;
```

```sql works
SELECT customer, sum(total) FROM orders GROUP BY customer HAVING sum(total) > 50 ORDER BY customer;
```

Keep conditions on single rows in `WHERE`. There they remove rows before the sum, and that changes the result:

```sql works
SELECT customer, sum(total) FROM orders WHERE total > 30 GROUP BY customer HAVING sum(total) > 50;
```

Ada has 65 in all, but only one order above 30, so she is not in this list.

## The row with the highest value

```sql fails
SELECT * FROM orders WHERE total = max(total);
```

```sql works
SELECT * FROM orders WHERE total = (SELECT max(total) FROM orders);
```

If you want one row even when two are equal, `ORDER BY total DESC NULLS LAST LIMIT 1` is simpler. Without `NULLS LAST`,
a row with an empty total comes first.

## In an UPDATE

The message is the same with another word at the end:

```sql setup
CREATE TABLE customers (name text PRIMARY KEY, spent integer);
INSERT INTO customers VALUES ('Ada'), ('Grace');
```

```sql fails
UPDATE customers SET spent = sum(orders.total) FROM orders WHERE orders.customer = customers.name;
```

Add up first, and then write:

```sql works
UPDATE customers SET spent = sums.total
FROM (SELECT customer, sum(total) AS total FROM orders GROUP BY customer) AS sums
WHERE sums.customer = customers.name;
SELECT * FROM customers ORDER BY name;
```

`GROUP BY` can end the message as well. Then one of the things that you group by is an aggregate itself, which is easy to
miss when you group by a position such as `GROUP BY 2`.
