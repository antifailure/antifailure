---
title: case not found
description: A CASE statement in PL/pgSQL has no branch for this value and no ELSE. Unlike CASE in SQL, it does not give null. When you want that error.
message: case not found
kind: query
related: control-reached-end-of-function-without-return, invalid-input-value-for-enum, query-returned-more-than-one-row
---
**A `CASE` statement in PL/pgSQL found no branch that fits, and it has no `ELSE`.** Add the missing branch, or an `ELSE` that says what should happen with all other values.

```sql setup
CREATE FUNCTION shipping_days(country text) RETURNS integer LANGUAGE plpgsql AS $$
BEGIN
  CASE country
    WHEN 'DE' THEN RETURN 2;
    WHEN 'FR' THEN RETURN 4;
  END CASE;
END $$;
```

```sql fails
SELECT shipping_days('IT');
```

## There are two kinds of CASE

The one in SQL is an expression. It ends with `END`, and without a match it gives `null`:

```sql works
SELECT CASE 'IT' WHEN 'DE' THEN 2 WHEN 'FR' THEN 4 END IS NULL AS no_match;
```

The one above is a statement. It ends with `END CASE`, and without a match it stops. So the same lines, moved from a query into a function, behave differently.

## Null fits nowhere

A comparison with `null` is never true, so this fails even if you list `NULL` as a branch:

```sql fails
DO $$
BEGIN
  CASE NULL::text
    WHEN 'DE' THEN RAISE NOTICE 'Germany';
    WHEN NULL THEN RAISE NOTICE 'nothing';
  END CASE;
END $$;
```

Only `ELSE` catches it.

## Repair it

If there is a sensible answer for the rest:

```sql works
CREATE OR REPLACE FUNCTION shipping_days(country text) RETURNS integer LANGUAGE plpgsql AS $$
BEGIN
  CASE country
    WHEN 'DE' THEN RETURN 2;
    WHEN 'FR' THEN RETURN 4;
    ELSE RETURN 9;
  END CASE;
END $$;
SELECT shipping_days('IT');
```

If there is none, keep the error, but make it a useful one. `ELSE RAISE EXCEPTION 'no shipping to %', country;` tells the reader of the log which value was missing. An
empty `ELSE` is the worst choice. The function goes on as if nothing had happened.
