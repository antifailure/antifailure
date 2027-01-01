---
title: "total" is not a known variable
description: PL/pgSQL does not know this name. It is missing under DECLARE, misspelled, or belongs to another block. How SELECT INTO differs from plain SQL.
message: "%s" is not a known variable
kind: query
related: query-has-no-destination-for-result-data, variable-is-declared-constant, for-loop-bound-cannot-be-null
---
**You put a value into a name that was never declared.** Add it under `DECLARE` with a type, above the `BEGIN`. PL/pgSQL makes no variable by itself, except for the counter of a `FOR` loop over
numbers.

```sql fails
DO $$
BEGIN
  total := 5;
END $$;
```

```sql works
DO $$
DECLARE total integer;
BEGIN
  total := 5;
  RAISE NOTICE 'total is %', total;
END $$;
```

## INTO means two different things

In plain SQL, `SELECT ... INTO name` makes a new table. In PL/pgSQL it fills a variable. So a line that works in psql fails here:

```sql fails
DO $$
BEGIN
  SELECT 1 AS id INTO copy_of_orders;
END $$;
```

If you want a table, use the form that means the same everywhere:

```sql works
DO $$
BEGIN
  CREATE TABLE copy_of_orders AS SELECT 1 AS id;
END $$;
SELECT * FROM copy_of_orders;
```

## The variable of a loop is gone after it

The counter only exists inside its loop. This one looks declared, and is not:

```sql fails
DO $$
BEGIN
  FOR i IN 1..3 LOOP
    NULL;
  END LOOP;
  i := 0;
END $$;
```

Declaring your own `i` ends the error, but the loop still uses one of its own. Yours is not touched:

```sql works
DO $$
DECLARE i integer := 100;
BEGIN
  FOR i IN 1..3 LOOP NULL; END LOOP;
  RAISE NOTICE 'i is %', i;
END $$;
```

To keep the last number, copy it into another variable inside the loop.
