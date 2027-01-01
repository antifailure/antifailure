---
title: query string argument of EXECUTE is null
description: Dynamic SQL was glued together with ||, and one part was null, so the whole text became null. Use format with %L and %I, or USING for values.
message: query string argument of EXECUTE is null
kind: query
related: null-values-cannot-be-formatted-as-an-sql-identifier, too-few-arguments-for-format, for-loop-bound-cannot-be-null
---
**One of the pieces that you joined with `||` was `null`, and text joined with `null` is `null` as a whole.** Do not glue values into the statement. Pass them with `USING`, where an empty value is allowed.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, city text);
INSERT INTO users VALUES (1, 'Ada', 'London');
CREATE FUNCTION set_city(who integer, new_city text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE 'UPDATE users SET city = ''' || new_city || ''' WHERE id = ' || who;
END $$;
```

```sql fails
SELECT set_city(1, NULL);
```

This function has a second, worse problem. A city such as `L'Aquila` breaks the statement, and somebody who means harm can put SQL of their own there. One change repairs both:

```sql works
CREATE OR REPLACE FUNCTION set_city(who integer, new_city text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE 'UPDATE users SET city = $1 WHERE id = $2' USING new_city, who;
END $$;
SELECT set_city(1, NULL);
SELECT * FROM users;
```

## Do you need EXECUTE at all

Only if a name in the statement changes, such as the table. For a name, use `format` with `%I`. If the name is `null`, that stops with an error of its own. Here nothing changes but the values, so a plain statement in the function does the same:

```sql works
CREATE OR REPLACE FUNCTION set_city(who integer, new_city text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  UPDATE users SET city = new_city WHERE id = who;
END $$;
SELECT set_city(1, 'L''Aquila');
SELECT city FROM users;
```

## Find the empty piece

With many pieces, print the statement before you run it. `format` with `%s` treats an empty value as an empty text, so you see where the hole is:

```sql works
DO $$
DECLARE part text;
BEGIN
  RAISE NOTICE '%', format('SELECT * FROM users %s ORDER BY id', part);
END $$;
```

That is also useful for a real `EXECUTE`, when a piece such as an extra condition is allowed to be missing.
