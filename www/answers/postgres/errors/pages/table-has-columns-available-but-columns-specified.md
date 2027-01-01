---
title: table "u" has 2 columns available but 3 columns specified
description: The list of new column names in brackets is longer than the table or query it belongs to. How the names are given out, and why fewer names are allowed.
message: table "%s" has %d columns available but %d columns specified | WITH query "%s" has %d columns available but %d columns specified
kind: query
related: column-does-not-exist, each-union-query-must-have-the-same-number-of-columns, column-definition-list-is-required
---
**The brackets after a short name, as in `users AS u (a, b, c)`, give the columns new names. You gave more names than there are columns.** Count what the table or the query
returns, and remove the names that are too many.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
```

```sql fails
SELECT * FROM users AS u (user_id, user_name, email);
```

```sql works
SELECT * FROM users AS u (user_id, user_name);
```

## In a WITH query

This is the more common place. Somebody removed a column from the `SELECT` and not from the list in front of it:

```sql fails
WITH people (id, name, letters) AS (
  SELECT id, name FROM users
)
SELECT * FROM people;
```

```sql works
WITH people (id, name, letters) AS (
  SELECT id, name, length(name) FROM users
)
SELECT * FROM people ORDER BY id;
```

If you give the names inside with `AS`, each name stands next to its value, and the two cannot drift apart.

## Too few names give no error

Names are given out from the left. What is left over keeps its own name:

```sql works
SELECT * FROM users AS u (user_id);
```

So if a new column arrives at the front or in the middle of a `SELECT`, all names after it move by one. The query still runs, and the values stand under the wrong names:

```sql works
WITH people (id, name) AS (
  SELECT length(name), id, name FROM users
)
SELECT * FROM people;
```

Here `id` is the number of letters and the first `name` is the id. The last column kept its own name, so now there are two called `name`. That is the only sign that
something is wrong.

## A list of values

The columns of `VALUES` are called `column1`, `column2` and so on. The brackets are the shortest way to give them real names:

```sql works
SELECT * FROM (VALUES (1, 'low'), (2, 'high')) AS levels (id, label);
```
