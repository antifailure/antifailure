---
title: recursive query "tree" does not have the form non-recursive-term UNION [ALL] recursive-term
description: A recursive WITH query needs a start, then UNION, then the step that refers to itself, in this order. With ORDER BY and LIMIT, which belong outside.
message: recursive query "%s" does not have the form non-recursive-term UNION [ALL] recursive-term | recursive reference to query "%s" must not appear within its non-recursive term | ORDER BY in a recursive query is not implemented | LIMIT in a recursive query is not implemented
kind: query
related: recursive-reference-must-not-appear-within, recursive-query-column-has-type, relation-does-not-exist
---
**A recursive query has two halves with `UNION` or `UNION ALL` between them: first the start, then the step that uses its own name.** One
half is missing, or the two are in the wrong order. `ORDER BY` and `LIMIT` go to the query below.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, manager_id integer);
INSERT INTO users VALUES (1, 'Ada', NULL), (2, 'Grace', 1), (3, 'Alan', 2), (4, 'Barbara', 1);
```

## No start

```sql fails
WITH RECURSIVE team AS (
  SELECT u.id, u.name FROM users u JOIN team ON u.manager_id = team.id
) SELECT * FROM team;
```

Postgres would not know where to begin. Say who the first person is:

```sql works
WITH RECURSIVE team AS (
  SELECT id, name FROM users WHERE id = 1
  UNION ALL
  SELECT u.id, u.name FROM users u JOIN team ON u.manager_id = team.id
) SELECT * FROM team ORDER BY id;
```

## The halves are swapped

```sql fails
WITH RECURSIVE team AS (
  SELECT u.id, u.name FROM users u JOIN team ON u.manager_id = team.id
  UNION ALL
  SELECT id, name FROM users WHERE id = 1
) SELECT * FROM team;
```

For a normal `UNION`, the order of the two would not matter. Here it does.

## ORDER BY or LIMIT inside

At the end of the second half, they count for the whole recursion, and that is not possible:

```sql fails
WITH RECURSIVE team AS (
  SELECT id, name FROM users WHERE id = 1
  UNION ALL
  SELECT u.id, u.name FROM users u JOIN team ON u.manager_id = team.id
  ORDER BY name
) SELECT * FROM team;
```

To see the people under their manager, collect the way to each of them, and sort by it outside:

```sql works
WITH RECURSIVE team AS (
  SELECT id, name, ARRAY[name] AS way FROM users WHERE id = 1
  UNION ALL
  SELECT u.id, u.name, way || u.name FROM users u JOIN team ON u.manager_id = team.id
) SELECT id, name, way FROM team ORDER BY way;
```

## A limit as a safety net

Inside, `LIMIT` is refused in the same way:

```sql fails
WITH RECURSIVE n AS (
  SELECT 1 AS i
  UNION ALL
  SELECT i + 1 FROM n LIMIT 3
) SELECT * FROM n;
```

In the query below it is allowed, and it even stops a recursion that has no end:

```sql works
WITH RECURSIVE n AS (
  SELECT 1 AS i
  UNION ALL
  SELECT i + 1 FROM n
) SELECT * FROM n LIMIT 3;
```

Use this while you try things out, and not in an app. With an `ORDER BY` next to the `LIMIT`, Postgres needs all rows first and never stops.
If two people were each other's manager, the query for the team would have no end either. `UNION` without `ALL`, or a `CYCLE` clause, prevents that.
