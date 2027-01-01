---
title: there is no parameter $1
description: The SQL has a $1, but no value was sent with it. Typical when you paste a query from a log into psql, or forget USING after EXECUTE.
message: there is no parameter $%d
kind: query
related: syntax-error-at-or-near-parameter, could-not-determine-data-type-of-parameter, bind-message-supplies-parameters
---
**The statement contains `$1`, but it was sent without any values, so `$1` stands for nothing.** Send the values with it, or
write them into the SQL if you only want to try something by hand.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
```

## A query from the log

Logs show the query as the app sent it, with its numbers. Pasted into `psql`, it has no values:

```sql fails
SELECT name FROM users WHERE id = $1;
```

`PREPARE` gives it some, and you do not need to change the text of the query:

```sql works
PREPARE q AS SELECT name FROM users WHERE id = $1;
EXECUTE q (2);
```

In `psql` from version 16 on, `\bind` is shorter:

```sql works from=16
SELECT name FROM users WHERE id = $1 \bind 2 \g
```

The values are in the log too, on the line `DETAIL`, if the server logs them. `EXPLAIN` has the same need. Put it in front of
the `EXECUTE`. From Postgres 16 on, `EXPLAIN (GENERIC_PLAN)` shows a plan without any values.

## In a function

`EXECUTE` runs a text of its own, and that text does not see the arguments of the function:

```sql setup
CREATE FUNCTION name_of(user_id integer) RETURNS text LANGUAGE plpgsql AS $$
DECLARE result text;
BEGIN
  EXECUTE 'SELECT name FROM users WHERE id = $1' INTO result;
  RETURN result;
END $$;
```

```sql fails
SELECT name_of(1);
```

```sql works
CREATE OR REPLACE FUNCTION name_of(user_id integer) RETURNS text LANGUAGE plpgsql AS $$
DECLARE result text;
BEGIN
  EXECUTE 'SELECT name FROM users WHERE id = $1' INTO result USING user_id;
  RETURN result;
END $$;
SELECT name_of(1);
```

## In an app

Look at the call that sends the query. The list of values is missing or in the wrong argument. Also check which sign your
driver uses. Some want `?` or `%s` and turn it into `$1` themselves, and then a `$1` that you write is passed on untouched.
