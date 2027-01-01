---
title: query returned more than one row
description: SELECT INTO STRICT in PL/pgSQL wants exactly one row. Why the version without STRICT is not a fix, because it picks any row in silence.
message: query returned more than one row | query returned no rows
kind: query
related: more-than-one-row-returned-by-a-subquery, record-is-not-assigned-yet, query-has-no-destination-for-result-data
---
**`INTO STRICT` in PL/pgSQL accepts exactly one row, and the query found more, or none.** The function is doing its job. Make the condition exact, or handle the two cases by
their names, `TOO_MANY_ROWS` and `NO_DATA_FOUND`.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Ada'), (3, 'Grace');
CREATE FUNCTION id_of(wanted text) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE result integer;
BEGIN
  SELECT id INTO STRICT result FROM users WHERE name = wanted;
  RETURN result;
END $$;
```

```sql fails
SELECT id_of('Ada');
```

```sql fails
SELECT id_of('Alan');
```

## What LIMIT 1 changes

`LIMIT 1` hides extra matches. With `STRICT`, the query still needs one row. For Ada, ordering by ID picks the smaller ID, 1:

```sql works
DO $$
DECLARE result integer;
BEGIN
  SELECT id INTO STRICT result FROM users WHERE name = 'Ada' ORDER BY id LIMIT 1;
  RAISE NOTICE 'picked ID % from % matches', result, (SELECT count(*) FROM users WHERE name = 'Ada');
END $$;
```

For Alan, the same lookup still raises `NO_DATA_FOUND`:

```sql fails
DO $$
DECLARE result integer;
BEGIN
  SELECT id INTO STRICT result FROM users WHERE name = 'Alan' ORDER BY id LIMIT 1;
END $$;
```

Remove `STRICT` and the missing row gives you `NULL` instead:

```sql works
DO $$
DECLARE result integer;
BEGIN
  SELECT id INTO result FROM users WHERE name = 'Alan' ORDER BY id LIMIT 1;
  RAISE NOTICE 'result is null: %', result IS NULL;
END $$;
```

Without `STRICT`, even an unlimited query keeps only the first match. Without an `ORDER BY`, you cannot rely on which
Ada it picks. If you mean to update one person, look them up by a unique ID instead of a name.

## UPDATE is strict without the word

With `RETURNING ... INTO` after an `INSERT`, `UPDATE` or `DELETE`, more than one row is always an error:

```sql fails
DO $$
DECLARE changed integer;
BEGIN
  UPDATE users SET name = 'Ada L.' WHERE name = 'Ada' RETURNING id INTO changed;
END $$;
```

No row is still accepted there. Look at `FOUND` after it.

## Answer both cases

```sql works
CREATE OR REPLACE FUNCTION id_of(wanted text) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE result integer;
BEGIN
  SELECT id INTO STRICT result FROM users WHERE name = wanted;
  RETURN result;
EXCEPTION
  WHEN NO_DATA_FOUND THEN RETURN NULL;
  WHEN TOO_MANY_ROWS THEN RAISE EXCEPTION 'there are several users with the name %', wanted;
END $$;
SELECT id_of('Grace') AS grace, id_of('Alan') IS NULL AS nobody;
```

## See the values

If the message appears in a log, you do not know which name was asked for. This setting adds it to the details:

```sql works
CREATE OR REPLACE FUNCTION id_of(wanted text) RETURNS integer LANGUAGE plpgsql AS $$
#print_strict_params on
DECLARE result integer;
BEGIN
  SELECT id INTO STRICT result FROM users WHERE name = wanted;
  RETURN result;
END $$;
```

```sql fails
SELECT id_of('Ada');
```
