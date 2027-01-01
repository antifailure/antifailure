---
title: null value not allowed for object key
description: A row has no name for its value when json_object_agg builds an object. How to filter those rows out, and how the text differs by function and version.
message: null value not allowed for object key | field name must not be null | argument %d: key must not be null | argument %d cannot be null
kind: query
related: argument-list-must-have-even-number-of-elements, null-values-cannot-be-formatted-as-an-sql-identifier
---
**You build a JSON object, and one of the names is `null`. A value may be missing in JSON, but a name may not.** Leave the
rows without a name out with `FILTER`, or give them a name with `coalesce`.

```sql setup
CREATE TABLE sales (country text, total integer);
INSERT INTO sales VALUES ('DE', 10), ('FR', 7), (NULL, 3);
```

```sql fails
SELECT json_object_agg(country, total) FROM sales;
```

```sql works
SELECT json_object_agg(country, total) FILTER (WHERE country IS NOT NULL) FROM sales;
```

That drops three sales from the result. If the sum has to be right, show them:

```sql works
SELECT json_object_agg(coalesce(country, 'unknown'), total) FROM sales;
```

## It often comes from a LEFT JOIN

An order without any lines has one row in the result, and all columns of the lines are empty there. Then `FILTER` is the right
answer, together with an empty object for "no lines":

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY);
CREATE TABLE lines (order_id integer, sku text, qty integer);
INSERT INTO orders VALUES (1), (2);
INSERT INTO lines VALUES (1, 'pen', 2);
```

```sql fails
SELECT o.id, jsonb_object_agg(l.sku, l.qty)
FROM orders o LEFT JOIN lines l ON l.order_id = o.id GROUP BY o.id;
```

```sql works
SELECT o.id, coalesce(jsonb_object_agg(l.sku, l.qty) FILTER (WHERE l.sku IS NOT NULL), '{}') AS lines
FROM orders o LEFT JOIN lines l ON l.order_id = o.id GROUP BY o.id ORDER BY o.id;
```

## jsonb_build_object

It counts its arguments and says which one is empty:

```sql fails
SELECT jsonb_build_object('id', 1, NULL, 2);
```
