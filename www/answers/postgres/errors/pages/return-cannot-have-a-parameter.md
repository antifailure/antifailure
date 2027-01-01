---
title: RETURN cannot have a parameter in function returning void
description: The kind of function decides what may stand after RETURN. The right form for void, sets, OUT parameters and procedures.
message: RETURN cannot have a parameter in function returning void | RETURN cannot have a parameter in function returning set | RETURN cannot have a parameter in function with OUT parameters | RETURN cannot have a parameter in a procedure
kind: query
related: control-reached-end-of-function-without-return, structure-of-query-does-not-match-function-result-type, return-type-mismatch-in-function
---
**There is a value after `RETURN`, and this kind of function does not give its result back in that way.** The end of the message says which kind it is. Change either the first line of the function or
the `RETURN`.

## void

```sql fails
CREATE FUNCTION add(a integer, b integer) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  RETURN a + b;
END $$;
```

The function said that it returns nothing. If it should, name the type:

```sql works
CREATE FUNCTION add(a integer, b integer) RETURNS integer LANGUAGE plpgsql AS $$
BEGIN
  RETURN a + b;
END $$;
SELECT add(2, 3);
```

A bare `RETURN;` is allowed in a `void` function. It leaves the function early.

## Several rows

`RETURNS SETOF` and `RETURNS TABLE` collect rows. `RETURN NEXT` adds one, and `RETURN QUERY` adds all rows of a query:

```sql fails
CREATE FUNCTION first_numbers(n integer) RETURNS SETOF integer LANGUAGE plpgsql AS $$
BEGIN
  RETURN 1;
END $$;
```

```sql works
CREATE FUNCTION first_numbers(n integer) RETURNS SETOF integer LANGUAGE plpgsql AS $$
BEGIN
  RETURN NEXT 0;
  RETURN QUERY SELECT * FROM generate_series(1, n);
END $$;
SELECT * FROM first_numbers(2);
```

These two do not end the function, although they start with the same word.

## OUT parameters

The result is whatever is in them at the end, so you only fill them:

```sql fails
CREATE FUNCTION split_name(full_name text, OUT first text, OUT last text) LANGUAGE plpgsql AS $$
BEGIN
  RETURN (split_part(full_name, ' ', 1), split_part(full_name, ' ', 2));
END $$;
```

```sql works
CREATE FUNCTION split_name(full_name text, OUT first text, OUT last text) LANGUAGE plpgsql AS $$
BEGIN
  first := split_part(full_name, ' ', 1);
  last := split_part(full_name, ' ', 2);
END $$;
SELECT * FROM split_name('Ada Lovelace');
```

## A procedure

`CREATE PROCEDURE` never has a return value. Give it an `INOUT` parameter, or make it a function.
