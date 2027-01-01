---
title: invalid UNION/INTERSECT/EXCEPT ORDER BY clause
description: After a UNION you can only sort by a column of the result, not by an expression or by a column of one table. How to sort the way you want.
message: invalid UNION/INTERSECT/EXCEPT ORDER BY clause
kind: query
related: each-union-query-must-have-the-same-number-of-columns, union-types-cannot-be-matched, position-is-not-in-select-list
---
**After a `UNION`, `ORDER BY` only knows the column names of the result. Expressions and functions are not allowed.** Put
the `UNION` into brackets, select from it, and sort outside.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE guests (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'ada'), (2, 'Grace');
INSERT INTO guests VALUES (1, 'Alan'), (2, 'barbara');
```

```sql fails
SELECT name FROM users
UNION ALL
SELECT name FROM guests
ORDER BY lower(name);
```

At this place the `ORDER BY` belongs to the whole `UNION`, not to the second query. A plain `ORDER BY name` is fine. For
anything more, go one level out:

```sql works
SELECT name FROM (
  SELECT name FROM users
  UNION ALL
  SELECT name FROM guests
) AS people
ORDER BY lower(name);
```

## One table first, then the other

Add a column that says where the row comes from, and sort by it:

```sql works
SELECT 1 AS part, name FROM users
UNION ALL
SELECT 2, name FROM guests
ORDER BY part, name;
```

Without an `ORDER BY`, the rows of the first query often come first, but Postgres does not promise it.

## Sort only one of the queries

To take the first row of each table, put each query into its own brackets. Then each can have its own `ORDER BY` and
`LIMIT`:

```sql works
(SELECT name FROM users ORDER BY lower(name) LIMIT 1)
UNION ALL
(SELECT name FROM guests ORDER BY lower(name) LIMIT 1);
```

Inside the brackets, functions are allowed again. The same error can also come from code that adds an `ORDER BY` to the
end of any query it gets, such as a table with sortable columns in an admin page.
