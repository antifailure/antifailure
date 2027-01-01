---
title: archive_orders(integer) is a procedure
description: A procedure is started with CALL and a function with SELECT. What each of them can do, and how a driver or an ORM picks the wrong one.
message: %s is a procedure | %s is not a procedure
kind: query
related: procedure-does-not-exist, function-does-not-exist, window-function-requires-an-over-clause
---
**Start a procedure with `CALL`, and a function with `SELECT`. You used one for the other.** The hint in the message says which
one you need.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text);
CREATE TABLE orders_archive (LIKE orders);
INSERT INTO orders VALUES (1, 'done'), (2, 'open'), (3, 'done');

CREATE PROCEDURE archive_orders(up_to integer) LANGUAGE sql AS $$
  WITH moved AS (DELETE FROM orders WHERE status = 'done' AND id <= up_to RETURNING *)
  INSERT INTO orders_archive SELECT * FROM moved;
$$;
CREATE FUNCTION count_open() RETURNS bigint LANGUAGE sql AS $$ SELECT count(*) FROM orders WHERE status = 'open' $$;
```

```sql fails
SELECT archive_orders(2);
```

```sql works
CALL archive_orders(2);
SELECT * FROM orders ORDER BY id;
```

The other way round:

```sql fails
CALL count_open();
```

```sql works
SELECT count_open();
```

## Which one to write

A function gives a value back and can be part of a query. A procedure cannot be part of a query, and it gives values back only through `OUT` parameters. But it may use `COMMIT` in the middle, so a long job can save its work in steps. That works only when the `CALL` is not inside a transaction that was open before. If you need neither, a function is the easier choice, because every tool can call it.

Changing one into the other needs a `DROP` first. `CREATE OR REPLACE` refuses to do it.

## In a function of your own

Inside PL/pgSQL it is the same. `PERFORM` works for a function, and a procedure needs `CALL`:

```sql fails
DO $$ BEGIN PERFORM archive_orders(3); END $$;
```

```sql works
DO $$ BEGIN CALL archive_orders(3); END $$;
SELECT count(*) FROM orders_archive;
```

## From an app

Some libraries have one method for "stored procedures" that sends `SELECT * FROM name(...)`, from the time before Postgres 11, when
there were only functions. For a real procedure, send the text `CALL name(...)` as a normal statement.
