---
title: op ANY/ALL (array) requires array on right side
description: After = ANY (...) stands a single value where Postgres needs an array. The difference between IN and ANY, and how to send a list from an app.
message: op ANY/ALL (array) requires array on right side
kind: query
related: operator-does-not-exist, bind-message-supplies-parameters, cannot-determine-type-of-empty-array, syntax-error-at-or-near-parameter
---
**`= ANY (...)` wants an array in the brackets, or a subquery, and there is a single value.** Use `IN` for a list that you write
out, and `ANY` for one array.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, roles text[]);
INSERT INTO users VALUES (1, 'Ada', '{admin,editor}'), (2, 'Grace', '{editor}'), (3, 'Alan', NULL);
```

```sql fails
SELECT name FROM users WHERE id = ANY (1);
```

```sql works
SELECT name FROM users WHERE id IN (1, 2);
```

```sql works
SELECT name FROM users WHERE id = ANY (ARRAY[1, 2]);
```

The two mean the same. An app is better off with `ANY`, because one array is one parameter, no matter how long it is.

## The app sends one value instead of a list

A list with a single entry is sometimes sent as the entry itself. Then the parameter is no array. Give the parameter a type, so
that the mistake shows in the app and not here:

```sql fails
PREPARE find_users (integer) AS SELECT name FROM users WHERE id = ANY ($1);
```

```sql works
PREPARE find_users (integer[]) AS SELECT name FROM users WHERE id = ANY ($1);
EXECUTE find_users ('{2}');
```

## The two sides are swapped

To ask whether a column with an array contains a value, the value stands on the left and the column on the right:

```sql fails
SELECT name FROM users WHERE roles = ANY ('admin'::text);
```

```sql works
SELECT name FROM users WHERE 'admin' = ANY (roles);
```

Alan has no roles at all, so the answer for him is neither yes nor no, and he is left out.

On a big table, write `roles @> '{admin}'` instead. A `GIN` index on `roles` can help with that form, and not with `ANY`:

```sql works
CREATE INDEX users_roles ON users USING gin (roles);
SELECT name FROM users WHERE roles @> '{admin}';
```
