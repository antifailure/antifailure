---
title: recursive query "tree" column 2 has type integer in non-recursive term but type numeric overall
description: The first half of a recursive query sets the column types, and the second half gives another one. Cast the column in the first half.
message: recursive query "%s" column %d has type %s in non-recursive term but type %s overall
kind: query
related: recursive-query-does-not-have-the-form, recursive-reference-must-not-appear-within, union-types-cannot-be-matched
---
**The first half of the recursive query decides the type of each column, and together with the second half a wider one is needed.** Cast the column in the first
half to the type that the message names after "but type".

```sql setup
CREATE TABLE parts (id integer PRIMARY KEY, parent_id integer, name varchar(50), weight numeric(6, 2));
INSERT INTO parts VALUES (1, NULL, 'bike', 9.50), (2, 1, 'wheel', 1.20), (3, 2, 'tyre', 0.60);
```

## A path of names

`name` is a `varchar(50)`. As soon as something is added to it with `||`, the limit of 50 is gone. A `varchar` with a limit and one without do not count as the same here:

```sql fails
WITH RECURSIVE tree AS (
  SELECT id, name AS path FROM parts WHERE parent_id IS NULL
  UNION ALL
  SELECT p.id, tree.path || ' > ' || p.name FROM parts p JOIN tree ON p.parent_id = tree.id
) SELECT * FROM tree;
```

A cast to `varchar` or to `text` in the first half repairs it:

```sql works
WITH RECURSIVE tree AS (
  SELECT id, name::text AS path FROM parts WHERE parent_id IS NULL
  UNION ALL
  SELECT p.id, tree.path || ' > ' || p.name FROM parts p JOIN tree ON p.parent_id = tree.id
) SELECT * FROM tree ORDER BY id;
```

In a normal `UNION`, Postgres would find a common type for you. A recursion cannot, because the second half already works with the result of the
first.

## A sum that starts with 0

A plain `0` is an `integer`, and the weights are `numeric`:

```sql fails
WITH RECURSIVE tree AS (
  SELECT id, 0 AS weight FROM parts WHERE parent_id IS NULL
  UNION ALL
  SELECT p.id, tree.weight + p.weight FROM parts p JOIN tree ON p.parent_id = tree.id
) SELECT * FROM tree;
```

```sql works
WITH RECURSIVE tree AS (
  SELECT id, 0::numeric AS weight FROM parts WHERE parent_id IS NULL
  UNION ALL
  SELECT p.id, tree.weight + p.weight FROM parts p JOIN tree ON p.parent_id = tree.id
) SELECT * FROM tree ORDER BY id;
```

## Do not cast the second half

Casting there to the type of the first half also stops the error. But `varchar(50)` then cuts a long path after 50 letters without a word, and
`integer` rounds the weights. Always make the first half wider, not the second one smaller.

## A list of ids

`ARRAY[id]` in the first half and `tree.ids || p.id` in the second fit together, if both ids have the same type. If one of them is `bigint`, cast
the first to `bigint[]`.
