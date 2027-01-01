---
title: structure of query does not match function result type
description: RETURN QUERY gives other column types than RETURNS TABLE promised. text and varchar count as different. How to read the details and where to cast.
message: structure of query does not match function result type
kind: query
related: return-type-mismatch-in-function, return-cannot-have-a-parameter, cached-plan-must-not-change-result-type
---
**The query after `RETURN QUERY` must have exactly the columns that the function promised, in the same order and with the same types. `DETAIL` names the first one that differs.** Cast that column in the query, or
change the promise.

```sql setup
CREATE TABLE users (id bigint PRIMARY KEY, name varchar(50));
INSERT INTO users VALUES (1, 'Ada');
CREATE FUNCTION all_users() RETURNS TABLE (user_id bigint, user_name text) LANGUAGE plpgsql AS $$
BEGIN
  RETURN QUERY SELECT id, name FROM users;
END $$;
```

```sql fails
SELECT * FROM all_users();
```

Before Postgres 18, the details give only the position of the column, without its name.

`varchar` and `text` are the same for most work, so this surprises people. For `RETURN QUERY` they are two types:

```sql works
CREATE OR REPLACE FUNCTION all_users() RETURNS TABLE (user_id bigint, user_name text) LANGUAGE plpgsql AS $$
BEGIN
  RETURN QUERY SELECT id, name::text FROM users;
END $$;
SELECT * FROM all_users();
```

## The other usual pair

`count(*)` is a `bigint`. A function that promises an `integer` fails:

```sql fails
CREATE FUNCTION number_of_users() RETURNS TABLE (total integer) LANGUAGE plpgsql AS $$
BEGIN
  RETURN QUERY SELECT count(*) FROM users;
END $$;
SELECT * FROM number_of_users();
```

## It breaks later

The function is not checked when it is made, and nobody checks it when the table changes. Here, a migration gives a column another type, and a function that worked stops:

```sql works
CREATE FUNCTION ids() RETURNS TABLE (user_id bigint) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT id FROM users; END $$;
SELECT * FROM ids();
ALTER TABLE users ALTER COLUMN id TYPE numeric;
```

```sql fails
SELECT * FROM ids();
```

If the function always returns whole rows of a table, `RETURNS SETOF users` follows the table by itself, and there is no list of types to keep up.
