---
title: procedure add_order(integer) does not exist
description: CALL found no procedure for these arguments. OUT arguments must be in the call too, and the types have to fit. How to see what is defined.
message: procedure %s does not exist
kind: query
related: is-a-procedure, function-does-not-exist, function-is-not-unique
---
**No procedure has this name with these arguments. If it has `OUT` arguments, you must give something for them as well, and `NULL`
will do.** Otherwise compare the types in the message with the definition.

```sql setup
CREATE TABLE orders (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, total integer);
CREATE PROCEDURE add_order(amount integer, OUT new_id integer) LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO orders (total) VALUES (amount) RETURNING id INTO new_id;
END $$;
```

```sql fails
CALL add_order(40);
```

For a function you leave `OUT` arguments out of the call. For a procedure you do not, since Postgres 14:

```sql works
CALL add_order(40, NULL);
```

The `NULL` only holds the place. What you write there is not used, and the result is one row with the new number.

## See what there is

```sql works
SELECT oid::regprocedure AS procedure, pg_get_function_arguments(oid) AS arguments
FROM pg_proc WHERE prokind = 'p' AND proname = 'add_order';
```

An empty answer means that the name is wrong or that a migration is missing in this database. `\df add_order` in `psql` shows the
same list.

## The types do not fit

```sql fails
CALL add_order(40.5, NULL);
```

A number with a point is `numeric`, and Postgres does not turn it into an `integer` in a call. Do it yourself, and decide what
happens to the rest:

```sql works
CALL add_order(floor(40.5)::integer, NULL);
SELECT * FROM orders ORDER BY id;
```

## In PL/pgSQL

There the place for `OUT` needs a variable, because the result has to go somewhere:

```sql works
DO $$
DECLARE order_id integer;
BEGIN
  CALL add_order(90, order_id);
  RAISE NOTICE 'the new order is %', order_id;
END $$;
```
