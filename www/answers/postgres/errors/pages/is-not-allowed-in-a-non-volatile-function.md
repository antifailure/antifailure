---
title: UPDATE is not allowed in a non-volatile function
description: The function is marked STABLE or IMMUTABLE and changes data. Why somebody marked it so, and what else the mark does, such as seeing old rows.
message: %s is not allowed in a non-volatile function
kind: query
related: return-type-mismatch-in-function, trigger-functions-can-only-be-called-as-triggers, permission-denied-for-table
---
**The function was marked `STABLE` or `IMMUTABLE`, which is a promise that it changes nothing, and now it wants to change a table.** Mark it `VOLATILE`, or take the change out of it.

```sql setup
CREATE TABLE pages (path text PRIMARY KEY, views integer DEFAULT 0);
INSERT INTO pages VALUES ('/');
CREATE FUNCTION view_page(wanted text) RETURNS integer LANGUAGE sql STABLE AS $$
  UPDATE pages SET views = views + 1 WHERE path = wanted RETURNING views
$$;
```

```sql fails
SELECT view_page('/');
```

```sql works
ALTER FUNCTION view_page VOLATILE;
SELECT view_page('/');
```

`VOLATILE` is also what you get if you write nothing. So the mark was put there on purpose, or it was copied.

## What the promise is good for

A `STABLE` function gives Postgres more freedom. It may use an index with the result, and call the function once, not once for each row. Do not mark a function `VOLATILE` only to be
on the safe side. If this one is used in an index or in a fast query, split it in two: one that reads and keeps the mark, and one that writes.

## A quieter mistake

A `STABLE` function sees the table as it was when the statement began. It does not see what the same statement has changed:

```sql works
CREATE FUNCTION views_stable() RETURNS integer LANGUAGE sql STABLE AS $$ SELECT views FROM pages WHERE path = '/' $$;
CREATE FUNCTION views_volatile() RETURNS integer LANGUAGE sql VOLATILE AS $$ SELECT views FROM pages WHERE path = '/' $$;
UPDATE pages SET views = 50 WHERE path = '/' RETURNING views, views_stable() AS stable, views_volatile() AS volatile;
```

There is no error for that, only an old number.
