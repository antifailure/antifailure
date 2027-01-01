---
title: LIMIT #,# syntax is not supported
description: LIMIT 20, 10 is how MySQL skips rows. In Postgres it is LIMIT 10 OFFSET 20, with the numbers the other way round. With a faster way to page.
message: LIMIT #,# syntax is not supported
kind: query
related: syntax-error-from-mysql-or-sql-server, argument-of-limit-must-not-contain-variables, position-is-not-in-select-list
---
**`LIMIT 20, 10` is MySQL. In Postgres write `LIMIT 10 OFFSET 20`.** Mind the order: in MySQL the first number is how
many rows to skip, and here the number after `LIMIT` is how many rows you get.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text);
INSERT INTO products SELECT n, 'product ' || n FROM generate_series(1, 100) n;
```

```sql fails
SELECT id, name FROM products ORDER BY id LIMIT 20, 3;
```

```sql works
SELECT id, name FROM products ORDER BY id LIMIT 3 OFFSET 20;
```

MySQL knows the form with `OFFSET` too, so a query that has to run on both can use it.

## Always with ORDER BY

Without `ORDER BY` Postgres may return the rows in any order. Two pages can then show the same row, or none of them
shows it.

## A better way for later pages

`OFFSET` reads the rows that it skips. The plan shows it: to give you 3 rows, it reads 93 from the index.

```sql works
EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF)
SELECT id, name FROM products ORDER BY id LIMIT 3 OFFSET 90;
```

If you know the last row of the page before, start there:

```sql works
SELECT id, name FROM products WHERE id > 90 ORDER BY id LIMIT 3;
```

With an index on the sorted column this takes about as long for the last page as for the first. It also does not jump
when somebody adds a row in between. What it cannot do is go straight to page 50. If
several rows can have the same value in the sorted column, sort by `id` as well and compare both, or rows get lost between two pages.
