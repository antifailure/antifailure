---
title: query has no destination for result data
description: A SELECT in PL/pgSQL returns rows, and nothing takes them. Use PERFORM, INTO or RETURN QUERY. Which one is right depends on what you want.
message: query has no destination for result data
kind: query
related: structure-of-query-does-not-match-function-result-type, query-returned-more-than-one-row, control-reached-end-of-function-without-return
---
**In a PL/pgSQL function, a `SELECT` must say where its result goes. Yours does not.** Write `PERFORM` if you do not need the result, `INTO` to keep it in a
variable, or `RETURN QUERY` to give it back.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
CREATE FUNCTION tell(message text) RETURNS void LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE '%', message; END $$;
```

```sql fails
DO $$
BEGIN
  SELECT tell('hello');
END $$;
```

## You only want the function to run

Put `PERFORM` in the place of the word `SELECT`:

```sql works
DO $$
BEGIN
  PERFORM tell('hello');
END $$;
```

The failed run above printed `hello` too. Postgres calls the function first and only then finds that nobody takes the result.

The hint names `PERFORM`, but it is wrong if you wanted the rows. Then the error is gone, and the result as well.

## You want the value

```sql works
CREATE FUNCTION name_of(wanted integer) RETURNS text LANGUAGE plpgsql AS $$
DECLARE result text;
BEGIN
  SELECT name INTO result FROM users WHERE id = wanted;
  RETURN result;
END $$;
SELECT name_of(2);
```

## You want all rows

```sql works
CREATE FUNCTION all_users() RETURNS SETOF users LANGUAGE plpgsql AS $$
BEGIN
  RETURN QUERY SELECT * FROM users ORDER BY id;
END $$;
SELECT * FROM all_users();
```

If the function does nothing else, `LANGUAGE sql` is simpler. There, a plain `SELECT` as the last statement is the result.

## INSERT ... RETURNING

This returns rows too, so it has the same rule:

```sql fails
DO $$
BEGIN
  INSERT INTO users VALUES (3, 'Alan') RETURNING id;
END $$;
```

Leave `RETURNING` out, or add `INTO`.
