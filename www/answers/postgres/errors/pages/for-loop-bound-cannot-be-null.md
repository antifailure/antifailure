---
title: upper bound of FOR loop cannot be null
description: array_length of an empty array is null, not zero, and the loop stops with an error. Use cardinality or FOREACH, and protect an array that is null.
message: upper bound of FOR loop cannot be null | lower bound of FOR loop cannot be null | FOREACH expression must not be null
kind: query
related: query-string-argument-of-execute-is-null, step-size-cannot-equal-zero, is-not-a-known-variable
---
**The number at the end of the loop is `null`. If it comes from `array_length`, your array is empty or `null`, because the length of an empty array is `null` and not 0.** Use `cardinality`, or loop with `FOREACH`.

```sql setup
CREATE FUNCTION greet(names text[]) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  FOR i IN 1..array_length(names, 1) LOOP
    RAISE NOTICE 'hello %', names[i];
  END LOOP;
END $$;
```

```sql works
SELECT greet(ARRAY['Ada', 'Grace']);
```

```sql fails
SELECT greet('{}');
```

## Loop over the elements

`FOREACH` needs no numbers, and an empty array just means no round:

```sql works
CREATE OR REPLACE FUNCTION greet(names text[]) RETURNS void LANGUAGE plpgsql AS $$
DECLARE name text;
BEGIN
  FOREACH name IN ARRAY names LOOP
    RAISE NOTICE 'hello %', name;
  END LOOP;
END $$;
SELECT greet('{}');
```

But an array that is `null` still stops it:

```sql fails
SELECT greet(NULL);
```

`array_agg` gives you such a `null` when there are no rows. So the two cases, empty and missing, both come up in practice. This handles both:

```sql works
CREATE OR REPLACE FUNCTION greet(names text[]) RETURNS void LANGUAGE plpgsql AS $$
DECLARE name text;
BEGIN
  FOREACH name IN ARRAY coalesce(names, '{}') LOOP
    RAISE NOTICE 'hello %', name;
  END LOOP;
END $$;
SELECT greet(NULL);
SELECT greet(ARRAY['Ada']);
```

If you need the number of the element, count from 1 to `cardinality(names)`, with the same `coalesce` around the array.

## A bound from a table

`max(id)` of an empty table is `null` as well. `coalesce(max(id), 0)` gives a loop from 1 to 0, which runs zero times and is no error:

```sql works
DO $$
BEGIN
  FOR i IN 1..0 LOOP RAISE NOTICE 'never'; END LOOP;
  RAISE NOTICE 'done';
END $$;
```
