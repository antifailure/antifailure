---
title: FOR UPDATE is not allowed with DISTINCT clause
description: A row of a grouped or distinct result is not a row in the table, so it cannot be locked. Lock the rows in a subquery first. With job queues.
message: %s is not allowed with DISTINCT clause | %s is not allowed with GROUP BY clause | %s is not allowed with aggregate functions | %s is not allowed with window functions | %s is not allowed with UNION/INTERSECT/EXCEPT | %s is not allowed with HAVING clause
kind: query
related: for-update-cannot-be-applied-to-the-nullable-side, relation-in-for-update-clause-not-found, deadlock-detected
---
**`FOR UPDATE` locks rows of a table, and after `DISTINCT`, `GROUP BY`, `count` or `UNION` the result has no such rows any more.** Lock the rows in a
subquery, and group or count around it.

```sql setup
CREATE TABLE seats (id integer PRIMARY KEY, section text, taken_by text);
INSERT INTO seats VALUES (1, 'A', NULL), (2, 'A', 'Ada'), (3, 'B', NULL), (4, 'B', NULL);
```

```sql fails
SELECT DISTINCT section FROM seats WHERE taken_by IS NULL FOR UPDATE;
```

```sql fails
SELECT count(*) FROM seats WHERE section = 'B' AND taken_by IS NULL FOR UPDATE;
```

```sql works
BEGIN;
SELECT count(*) FROM (
  SELECT id FROM seats WHERE section = 'B' AND taken_by IS NULL FOR UPDATE
) AS free;
```

Both free seats in section B are locked now, until the transaction ends. Nobody else can take them:

```sql works b
SELECT id FROM seats WHERE taken_by IS NULL ORDER BY id FOR UPDATE SKIP LOCKED;
```

```sql works
COMMIT;
```

## Only rows that exist can be locked

A lock on the counted rows does not stop anybody from adding a new one. So "count, and insert if there are fewer than ten" is not safe this way.
Lock a row that stands for the whole, such as the section or the event, and count then.

## Take one job from a list

This is the usual reason to lock and pick at once. `ORDER BY` and `LIMIT` are allowed together with `FOR UPDATE`:

```sql works
UPDATE seats SET taken_by = 'Grace'
WHERE id = (
  SELECT id FROM seats WHERE taken_by IS NULL ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING *;
```

`SKIP LOCKED` lets several workers do this at the same time, and each gets another row.

## From an ORM

A method with a name like "lock" adds `FOR UPDATE` to the end of whatever the query is. If the same query object is used for a count or with
`distinct`, you get this message. Load the ids with the lock first, and the rest in a second query.
