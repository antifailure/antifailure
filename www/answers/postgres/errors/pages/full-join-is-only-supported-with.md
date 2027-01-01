---
title: FULL JOIN is only supported with merge-joinable or hash-joinable join conditions
description: A FULL JOIN needs an equality in its condition. For a range, an OR or a LIKE, join from both sides and put the results together with UNION ALL.
message: FULL JOIN is only supported with merge-joinable or hash-joinable join conditions
kind: query
related: operator-does-not-exist, each-union-query-must-have-the-same-number-of-columns, column-specified-in-using-clause-does-not-exist
---
**A `FULL JOIN` needs at least one `=` between the left table and the right one.** With only a range or an `OR`, Postgres cannot do it.
Take a `LEFT JOIN` and add the rows of the right table that found no partner.

```sql setup
CREATE TABLE prices (id integer PRIMARY KEY, price integer, valid daterange);
CREATE TABLE sales (id integer PRIMARY KEY, sold_on date);
INSERT INTO prices VALUES (1, 40, '[2026-01-01,2026-02-01)'), (2, 45, '[2026-02-01,2026-03-01)');
INSERT INTO sales VALUES (10, '2026-01-10'), (11, '2026-05-01');
```

All sales and all prices, together where they fit:

```sql fails
SELECT s.id AS sale, p.price FROM sales s FULL JOIN prices p ON p.valid @> s.sold_on;
```

With `LEFT JOIN` the same condition is fine, because Postgres can go through the left table row by row. For a full join it also has to remember which rows
of the right table were never used. It only does that when it can sort or hash both sides by equal values.

```sql works
SELECT s.id AS sale, p.price FROM sales s LEFT JOIN prices p ON p.valid @> s.sold_on
UNION ALL
SELECT NULL, p.price FROM prices p
WHERE NOT EXISTS (SELECT 1 FROM sales s WHERE p.valid @> s.sold_on)
ORDER BY sale;
```

Sale 11 has no price, and the price of 45 has no sale. Use `UNION ALL` and not `UNION`, or two equal rows become one.

## If there is an equality as well

A range next to an `=` is no problem:

```sql works
SELECT s.id AS sale, p.id AS price_id FROM sales s FULL JOIN prices p ON p.id = s.id AND p.valid @> s.sold_on ORDER BY 1, 2;
```

## OR in the condition

"The same email or the same phone" is the other common case:

```sql fails
SELECT * FROM sales s FULL JOIN prices p ON p.id = s.id OR p.price = s.id;
```

Treat it in the same way, or think about whether you need the full join at all. Often one side is a complete list, and a `LEFT JOIN` from there is enough.
