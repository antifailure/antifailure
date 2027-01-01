---
title: UNION types text and integer cannot be matched
description: A column has one type in the first query and another type in the second. The same rule holds for CASE, COALESCE, VALUES and ARRAY. How to make them equal.
message: %s types %s and %s cannot be matched
kind: query
related: each-union-query-must-have-the-same-number-of-columns, operator-does-not-exist, invalid-union-order-by-clause
---
**A column of the result can only have one type, and here two parts give it different ones.** Cast one of them. In a
`UNION`, first check that the columns are in the same order in both queries, because Postgres goes by position and not
by name.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, created date);
CREATE TABLE teams (id integer PRIMARY KEY, name text, size integer);
INSERT INTO users VALUES (1, 'Ada', '2026-01-10');
INSERT INTO teams VALUES (7, 'Tools', 4);
```

## The order is different

```sql fails
SELECT name, id FROM users
UNION ALL
SELECT id, name FROM teams;
```

```sql works
SELECT name, id FROM users
UNION ALL
SELECT name, id FROM teams;
```

You were lucky to get an error. If the two columns that change places have the same type, Postgres mixes them and says
nothing. Avoid `SELECT *` in a `UNION`, since a new column can change the order.

## The types are really different

```sql fails
SELECT name, created FROM users
UNION ALL
SELECT name, size FROM teams;
```

If they belong into one column, turn both into text. If they do not, give each its own column. A `NULL` needs no cast
when only two queries are joined:

```sql works
SELECT name, created, NULL AS size FROM users
UNION ALL
SELECT name, NULL, size FROM teams;
```

## Three queries and two NULLs

Postgres joins the first two queries before it looks at the third. Two bare `NULL` become text, and then the number does
not fit any more:

```sql fails
SELECT NULL AS size UNION ALL SELECT NULL UNION ALL SELECT size FROM teams;
```

```sql works
SELECT NULL::integer AS size UNION ALL SELECT NULL UNION ALL SELECT size FROM teams;
```

## CASE and COALESCE

All branches of a `CASE` make one value too, so they follow the same rule:

```sql fails
SELECT name, CASE WHEN size > 3 THEN size ELSE name END FROM teams;
```

```sql fails
SELECT coalesce(size, name) FROM teams;
```

```sql works
SELECT name, CASE WHEN size > 3 THEN size::text ELSE 'small' END AS size FROM teams;
```
