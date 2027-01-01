---
title: each UNION query must have the same number of columns
description: One of the queries in a UNION returns more columns than the other. Often SELECT * is the reason after a migration. How to fill the gaps.
message: each %s query must have the same number of columns
kind: query
related: union-types-cannot-be-matched, invalid-union-order-by-clause, insert-has-more-expressions-than-target-columns
---
**The queries around `UNION` do not return the same number of columns.** Write the columns out in both, and put `NULL`
or a fixed value where one side has nothing to offer. `INTERSECT` and `EXCEPT` follow the same rule.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
CREATE TABLE orders_archive (id integer PRIMARY KEY, total integer);
INSERT INTO orders VALUES (3, 90);
INSERT INTO orders_archive VALUES (1, 40), (2, 25);
```

## It worked until yesterday

A live table and its archive have the same columns at first, so this is fine:

```sql works
SELECT * FROM orders UNION ALL SELECT * FROM orders_archive ORDER BY id;
```

Then somebody adds a column to one of them:

```sql fails
ALTER TABLE orders ADD COLUMN coupon text;
SELECT * FROM orders UNION ALL SELECT * FROM orders_archive ORDER BY id;
```

The `ALTER` went through. Only the query broke. Name the columns, and fill the one that the archive does not have:

```sql works
SELECT id, total, coupon FROM orders
UNION ALL
SELECT id, total, NULL FROM orders_archive
ORDER BY id;
```

The names in the result come from the first query, so the `NULL` in the second one needs no name.

## In a view

A view with `SELECT *` keeps the list of columns from the day it was made. It goes on working after the `ALTER`, but it
does not show the new column. The error then comes on the day when you create the view again, for example in a
migration. A restore from `pg_dump` is safe, because the dump names each column.

## UNION is slower than UNION ALL

If you came here to join two lists, check which one you want. `UNION` removes equal rows, and for that it has to compare
all of them. `UNION ALL` keeps everything:

```sql works
SELECT total FROM orders_archive UNION SELECT 25 ORDER BY total;
```

```sql works
SELECT total FROM orders_archive UNION ALL SELECT 25 ORDER BY total;
```
