---
title: return type mismatch in function declared to return integer
description: The last statement of an SQL function does not give what the first line promises. A missing RETURNING, a missing column, or another type.
message: return type mismatch in function declared to return %s
kind: query
related: structure-of-query-does-not-match-function-result-type, return-cannot-have-a-parameter, is-not-allowed-in-a-non-volatile-function
---
**An SQL function returns the result of its last statement, and that does not fit the type after `RETURNS`. `DETAIL` says what came out.** Repair the last statement, or change the promised type.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
```

## The last statement gives nothing

An `INSERT` alone has no result:

```sql fails
CREATE FUNCTION add_user(new_id integer, new_name text) RETURNS integer LANGUAGE sql AS $$
  INSERT INTO users VALUES (new_id, new_name);
$$;
```

```sql works
CREATE FUNCTION add_user(new_id integer, new_name text) RETURNS integer LANGUAGE sql AS $$
  INSERT INTO users VALUES (new_id, new_name) RETURNING id;
$$;
SELECT add_user(1, 'Ada');
```

If there is nothing to give back, write `RETURNS void`.

## Another type

```sql fails
CREATE FUNCTION first_name() RETURNS integer LANGUAGE sql AS $$ SELECT name FROM users LIMIT 1 $$;
```

Text does not become a number by itself, so you have to write the cast, or promise `text`.

Between number types, Postgres converts without a word. That is handy for a count, which is a `bigint`. It is less so for a price, because the result is rounded:

```sql works
CREATE FUNCTION price() RETURNS integer LANGUAGE sql AS $$ SELECT 2.6 $$;
SELECT price();
```

There is no error for that, so look twice at the promised type.

## Columns are missing

For a table, the number has to be right as well. The message then says "record":

```sql fails
CREATE FUNCTION all_users() RETURNS TABLE (user_id integer, user_name text) LANGUAGE sql AS $$ SELECT id FROM users $$;
```

## Found early

You learn it when you make the function. A PL/pgSQL function with the same mistake is accepted and fails at its first call. But the same check also stops a migration, when the
function is made before the table that it reads. `SET check_function_bodies = off` puts the check off. A file from `pg_dump` has this line already:

```sql works
SET check_function_bodies = off;
CREATE FUNCTION early() RETURNS integer LANGUAGE sql AS $$ SELECT id FROM not_there_yet $$;
```
