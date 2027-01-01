---
title: WITH clause containing a data-modifying statement must be at the top level
description: An INSERT, UPDATE or DELETE in WITH may not be inside a subquery or a view. Move the WITH to the start of the statement, before the INSERT.
message: WITH clause containing a data-modifying statement must be at the top level
kind: query
related: with-query-does-not-have-a-returning-clause, relation-does-not-exist, cannot-insert-multiple-commands
---
**A `WITH` that changes data has to stand at the very beginning of the statement, not inside brackets.** Move it to the front. The rest of the
query can stay as it is.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text);
CREATE TABLE orders_archive (id integer PRIMARY KEY, status text);
INSERT INTO orders VALUES (1, 'done'), (2, 'open'), (3, 'done');
```

```sql fails
SELECT count(*) FROM (
  WITH gone AS (DELETE FROM orders WHERE status = 'done' RETURNING id)
  SELECT * FROM gone
) AS x;
```

```sql works
BEGIN;
WITH gone AS (DELETE FROM orders WHERE status = 'done' RETURNING id)
SELECT count(*) FROM gone;
ROLLBACK;
```

A subquery may run once, many times or not at all, depending on the plan. A `DELETE` has to run exactly once, so it cannot live there.

## Moving rows to another table

Even without brackets, the place matters. After the name of the table, the `WITH` belongs to the `SELECT` and not to the whole statement:

```sql fails
INSERT INTO orders_archive
WITH gone AS (DELETE FROM orders WHERE status = 'done' RETURNING *)
SELECT * FROM gone;
```

```sql works
WITH gone AS (DELETE FROM orders WHERE status = 'done' RETURNING *)
INSERT INTO orders_archive SELECT * FROM gone;
SELECT * FROM orders_archive ORDER BY id;
```

## A tool puts your query into brackets

This is how it often happens without any mistake of yours. A query builder that adds paging, or a report tool that counts rows, wraps the text as
`SELECT * FROM (your query) AS x`. Then no `WITH` with a change can work. Send the statement past the tool, as raw SQL.

## All parts see the same data

Each part of the statement sees the tables as they were at the start. So this still counts the row that the first part deletes:

```sql works
WITH gone AS (DELETE FROM orders WHERE id = 2)
SELECT count(*) FROM orders;
```

```sql works
SELECT count(*) FROM orders;
```

Use `RETURNING` to hand rows from one part to the next.
