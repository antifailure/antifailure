---
title: variable "tax" is declared CONSTANT
description: A constant in PL/pgSQL cannot get a new value, also not by INTO or a loop. When to drop the word, and why the start value is worked out each time.
message: variable "%s" is declared CONSTANT
kind: query
related: is-not-a-known-variable, query-has-no-destination-for-result-data
---
**The variable has the word `CONSTANT` in its declaration, and the function tries to change it.** Use a second variable for the new value. If the value is meant to change, take the word away.

```sql fails
CREATE FUNCTION price_with_tax(net numeric, reduced boolean) RETURNS numeric LANGUAGE plpgsql AS $$
DECLARE tax CONSTANT numeric := 0.19;
BEGIN
  IF reduced THEN
    tax := 0.07;
  END IF;
  RETURN round(net * (1 + tax), 2);
END $$;
```

Both values are constants. What changes is the one that is used:

```sql works
CREATE FUNCTION price_with_tax(net numeric, reduced boolean) RETURNS numeric LANGUAGE plpgsql AS $$
DECLARE
  normal_tax  CONSTANT numeric := 0.19;
  reduced_tax CONSTANT numeric := 0.07;
  tax numeric := CASE WHEN reduced THEN reduced_tax ELSE normal_tax END;
BEGIN
  RETURN round(net * (1 + tax), 2);
END $$;
SELECT price_with_tax(100, false) AS normal, price_with_tax(100, true) AS reduced;
```

## INTO counts as a change

A query cannot fill a constant in the body:

```sql fails
DO $$
DECLARE users_now CONSTANT integer := 0;
BEGIN
  SELECT count(*) INTO users_now FROM pg_roles WHERE false;
END $$;
```

But a declaration can hold a query. That is the way to read a value once and protect it afterwards:

```sql works
DO $$
DECLARE tables_now CONSTANT integer := (SELECT count(*) FROM pg_tables WHERE schemaname = 'public');
BEGIN
  RAISE NOTICE 'there are % tables', tables_now;
END $$;
```

The start value is worked out at each call of the function, so it is not fixed for ever. "Constant" only means that it stays the same during one call. For a value that several functions share, a small
table with settings is the better place.
