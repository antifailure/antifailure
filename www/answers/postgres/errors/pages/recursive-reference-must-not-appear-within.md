---
title: recursive reference to query "tree" must not appear within a subquery
description: The recursive part of a WITH query may name itself only once, in a plain join. What to do instead of a subquery, an outer join, a count or a maximum.
message: recursive reference to query "%s" must not appear within a subquery | recursive reference to query "%s" must not appear within an outer join | recursive reference to query "%s" must not appear more than once | aggregate functions are not allowed in a recursive query's recursive term
kind: query
related: recursive-query-does-not-have-the-form, recursive-query-column-has-type, infinite-recursion-detected-in-policy
---
**In the second half of a `WITH RECURSIVE` query, its own name may stand only once, in `FROM` or in an inner join.** A subquery, an outer
join, a second mention and `count` or `max` are all refused. Do that work before the recursion or after it.

```sql setup
CREATE TABLE parts (id integer PRIMARY KEY, parent_id integer, name text);
INSERT INTO parts VALUES (1, NULL, 'bike'), (2, 1, 'wheel'), (3, 2, 'tyre'), (4, 1, 'bell');
```

In each round, Postgres gives the second half only the rows that the round before has found, and not all rows so far. A subquery or a
`max` over "all of them" would get a wrong answer, so it is not allowed.

## In a subquery

```sql fails
WITH RECURSIVE tree AS (
  SELECT id, name FROM parts WHERE id = 1
  UNION ALL
  SELECT id, name FROM parts WHERE parent_id IN (SELECT id FROM tree)
) SELECT * FROM tree;
```

```sql works
WITH RECURSIVE tree AS (
  SELECT id, name FROM parts WHERE id = 1
  UNION ALL
  SELECT p.id, p.name FROM parts p JOIN tree ON p.parent_id = tree.id
) SELECT * FROM tree ORDER BY id;
```

## In a LEFT JOIN

```sql fails
WITH RECURSIVE tree AS (
  SELECT id, name FROM parts WHERE id = 1
  UNION ALL
  SELECT p.id, p.name FROM parts p LEFT JOIN tree ON p.parent_id = tree.id
) SELECT * FROM tree;
```

The name stands on the side that may have no partner. Then parts without a parent in the last round would come back again and again. An inner join,
as above, is what you want. The other way round, `tree LEFT JOIN parts`, is accepted and even worse: each part without children gives a row of
`NULL`, in every round, and with `UNION ALL` the query never ends.

## Twice

Joining the name with itself, to take two steps in one round, is not possible either:

```sql fails
WITH RECURSIVE tree AS (
  SELECT id, name FROM parts WHERE id = 1
  UNION ALL
  SELECT p.id, p.name FROM parts p JOIN tree a ON p.parent_id = a.id JOIN tree b ON b.id = a.id
) SELECT * FROM tree;
```

## Counting

```sql fails
WITH RECURSIVE tree AS (
  SELECT id, 0 AS level FROM parts WHERE id = 1
  UNION ALL
  SELECT p.id, max(tree.level) + 1 FROM parts p JOIN tree ON p.parent_id = tree.id GROUP BY p.id
) SELECT * FROM tree;
```

Carry the level along, and look for the highest one at the end:

```sql works
WITH RECURSIVE tree AS (
  SELECT id, 0 AS level FROM parts WHERE id = 1
  UNION ALL
  SELECT p.id, tree.level + 1 FROM parts p JOIN tree ON p.parent_id = tree.id
) SELECT max(level) AS depth, count(*) AS parts FROM tree;
```
