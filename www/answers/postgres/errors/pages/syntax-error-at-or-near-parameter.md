---
title: syntax error at or near "$1"
description: A parameter can only stand for a value, not for a table, a column or a direction. How to put a name into SQL safely, and what to do with IN and INTERVAL.
message: syntax error at or near "$1"
kind: query
related: could-not-determine-data-type-of-parameter, syntax-error-at-or-near, there-is-no-parameter
---
**A parameter such as `$1` can only take the place of a value. Here it stands where Postgres needs a name or a
keyword.** Put table and column names into the text of the SQL, from a list that you control, and keep parameters
for the values.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, created_at timestamptz DEFAULT now());
INSERT INTO users (id, name) VALUES (1, 'Ada'), (2, 'Grace');
```

`PREPARE` does the same as a driver that sends SQL and values apart. A table cannot be a parameter:

```sql fails
PREPARE all_of AS SELECT * FROM $1;
```

Postgres has to know the table when it plans the query, and the value only comes later.

## INTERVAL and other words in front of a text

This one looks like a value and still fails, because `INTERVAL '7 days'` is one written constant:

```sql fails
PREPARE recent AS SELECT name FROM users WHERE created_at > now() - INTERVAL $1;
```

Cast the parameter instead:

```sql works
PREPARE recent AS SELECT name FROM users WHERE created_at > now() - $1::interval ORDER BY id;
EXECUTE recent ('7 days');
```

## A list for IN

`IN $1` fails too. Send one array and compare with `ANY`:

```sql fails
PREPARE some_users AS SELECT name FROM users WHERE id IN $1;
```

```sql works
PREPARE some_users AS SELECT name FROM users WHERE id = ANY ($1) ORDER BY id;
EXECUTE some_users ('{1,2}');
```

## When the name really changes

Let Postgres quote the name. `format` with `%I` does that, and `%L` is for values:

```sql works
SELECT format('SELECT count(*) FROM %I', 'users');
```

In the app, compare the name with a fixed list first. A name from a request that goes straight into SQL is a hole.

## The one that gives no error

`ORDER BY $1` is accepted, and it does not sort. Postgres sorts by the text itself, which is the same for each row:

```sql works
PREPARE sorted (text) AS SELECT name FROM users ORDER BY $1, id DESC;
EXECUTE sorted ('name');
```

The names are in the order of `id DESC`, not of `name`.
