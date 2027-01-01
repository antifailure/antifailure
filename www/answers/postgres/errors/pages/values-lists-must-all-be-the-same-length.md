---
title: VALUES lists must all be the same length
description: In an INSERT with many rows, one row has more or fewer values than the first. How to find it, and how to leave a value out in one row.
message: VALUES lists must all be the same length
kind: query
related: insert-has-more-expressions-than-target-columns, default-is-not-allowed-in-this-context, union-types-cannot-be-matched
---
**The rows after `VALUES` do not have the same number of values. The `^` points at the first row that differs from the
first one.** Give each row all its values, and write `DEFAULT` or `NULL` where one has none.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text, status text DEFAULT 'new', price integer);
```

```sql fails
INSERT INTO products (id, name, price) VALUES
  (1, 'Lamp', 40),
  (2, 'Chair'),
  (3, 'Table', 90);
```

```sql works
INSERT INTO products (id, name, price) VALUES
  (1, 'Lamp', 40),
  (2, 'Chair', NULL),
  (3, 'Table', 90);
```

## Rows that do not have the same fields

Code that builds one insert from a list of objects gets here when some objects lack a field. Take the columns from all
objects, not from the first one. Then use `DEFAULT` for what is missing, so that the default of the table still counts:

```sql works
INSERT INTO products (id, name, status) VALUES
  (4, 'Shelf', DEFAULT),
  (5, 'Desk', 'sold');
SELECT * FROM products ORDER BY id;
```

The chair got `NULL` as its price, and the shelf got `new` as its status. These are two different things, so choose the
one that you mean.

## Send columns instead of rows

For many rows, one array for each column is easier to build and has a fixed number of parameters:

```sql works
INSERT INTO products (id, name)
SELECT * FROM unnest('{6,7}'::integer[], '{Bed,Sofa}'::text[]);
SELECT id, name FROM products WHERE id > 5 ORDER BY id;
```

Be careful, because arrays of different length are no error here. The shorter one is filled up with `NULL`:

```sql works
SELECT * FROM unnest('{8,9}'::integer[], '{Rug}'::text[]) AS rows (id, name);
```
