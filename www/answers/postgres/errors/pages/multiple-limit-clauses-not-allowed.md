---
title: multiple LIMIT clauses not allowed
description: A query in brackets already has a LIMIT or ORDER BY, and a second one was added behind it. Put the first into FROM. Typical for paging by a tool.
message: multiple LIMIT clauses not allowed | multiple ORDER BY clauses not allowed | multiple OFFSET clauses not allowed | multiple WITH clauses not allowed
kind: query
related: limit-comma-syntax-is-not-supported, invalid-union-order-by-clause, with-clause-containing-a-data-modifying-statement
---
**Brackets alone do not make a new level. `(SELECT ... LIMIT 10) LIMIT 5` is one query with two limits, and only one is allowed.** Put the inner query into `FROM`, and the outer part
counts for its result.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text, price integer);
INSERT INTO products VALUES (1, 'Lamp', 40), (2, 'Chair', 90), (3, 'Desk', 250), (4, 'Shelf', 60);
```

```sql fails
(SELECT * FROM products ORDER BY price DESC LIMIT 3) LIMIT 1;
```

```sql works
SELECT * FROM (SELECT * FROM products ORDER BY price DESC LIMIT 3) AS top ORDER BY price DESC LIMIT 1;
```

## The three most expensive, by name

Here two different orders are needed, one to choose and one to show:

```sql fails
(SELECT * FROM products ORDER BY price DESC LIMIT 3) ORDER BY name;
```

```sql works
SELECT * FROM (SELECT * FROM products ORDER BY price DESC LIMIT 3) AS top ORDER BY name;
```

## A tool that adds paging

A report tool or a query builder may put your query into brackets and add `LIMIT` and `OFFSET` for the current page. It works as long as your query has neither. Write your own limit one
level deeper, and the tool can add what it wants:

```sql works
(SELECT * FROM (SELECT * FROM products ORDER BY price DESC LIMIT 3) AS top) ORDER BY id LIMIT 2 OFFSET 0;
```

## Two WITH

If you put a query that starts with `WITH` into brackets and add a second `WITH` in front, the same rule stops you:

```sql fails
WITH cheap AS (SELECT * FROM products WHERE price < 100)
(WITH named AS (SELECT name FROM products) SELECT * FROM named);
```

Write both into one list with a comma. A later one may use an earlier one:

```sql works
WITH cheap AS (SELECT * FROM products WHERE price < 100),
     named AS (SELECT name FROM cheap)
SELECT * FROM named ORDER BY name;
```

Without brackets, a second `LIMIT` is a plain syntax error at that word.
