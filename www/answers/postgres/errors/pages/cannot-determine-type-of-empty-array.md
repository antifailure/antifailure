---
title: cannot determine type of empty array
description: ARRAY[] without entries says nothing about its type. Add a cast, or write '{}'. With the default for an array column, and lists built by code.
message: cannot determine type of empty array
kind: query
related: op-any-all-requires-array-on-right-side, could-not-determine-polymorphic-type, could-not-determine-data-type-of-parameter
---
**`ARRAY[]` takes its type from its entries, and it has none. Add the type, as in `ARRAY[]::integer[]`.** Postgres prints this
hint itself. Where a column or a parameter gives the type, `'{}'` is enough.

```sql setup
CREATE TABLE posts (id integer PRIMARY KEY, title text, tags text[]);
INSERT INTO posts VALUES (1, 'Hello', '{news}');
```

```sql fails
SELECT title FROM posts WHERE id = ANY (ARRAY[]);
```

```sql works
SELECT title FROM posts WHERE id = ANY (ARRAY[]::integer[]);
```

It finds nothing, which is right for an empty list. This error usually comes from code that writes `ARRAY[1, 2, 3]` out of a list.
It works until a user picks nothing. Send the array as a parameter, and an empty one is no special case.

## Even the type of the column does not help

You might expect Postgres to look at `tags` here, but it does not:

```sql fails
UPDATE posts SET tags = ARRAY[] WHERE id = 1;
```

```sql works
UPDATE posts SET tags = '{}' WHERE id = 1 RETURNING *;
```

`'{}'` is a plain text until it meets the column, and then it becomes an array of the right type.

## As a default

An empty array is easier for an app than `NULL`, so it is a good default:

```sql works
ALTER TABLE posts ALTER COLUMN tags SET DEFAULT '{}';
INSERT INTO posts (id, title) VALUES (2, 'Again') RETURNING *;
```

The default is only for new rows. Old rows with `NULL` stay as they are.

## Empty is not NULL

`array_length` of an empty array gives `NULL` and not 0. Use `cardinality` to count:

```sql works
SELECT array_length(tags, 1), cardinality(tags) FROM posts WHERE id = 2;
```
