---
title: VACUUM cannot be executed from a function
description: Functions and DO blocks run inside a transaction, and this statement cannot. How to run it for many tables without a function.
message: %s cannot be executed from a function | %s cannot be executed from a function or procedure
kind: migration
related: cannot-run-inside-a-transaction-block
---
**A function or a `DO` block always runs inside a transaction, and this statement needs to be outside of one.** Let the
database write the statements for you, and run them one by one from the client.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
CREATE TABLE invoices (id integer PRIMARY KEY, total integer);
```

```sql fails
DO $$
BEGIN
  VACUUM orders;
END $$;
```

`EXECUTE` does not get around it, because it runs in the same transaction:

```sql fails
DO $$
BEGIN
  EXECUTE 'CREATE INDEX CONCURRENTLY orders_total ON orders (total)';
END $$;
```

## Many tables at once

You wanted a loop, and `psql` has one. `\gexec` takes each value of the answer and runs it as a statement:

```sql works
SELECT format('CREATE INDEX CONCURRENTLY ON %I (total)', relname)
FROM pg_class WHERE relname IN ('orders', 'invoices') ORDER BY relname \gexec
```

```sql works
SELECT tablename, indexname FROM pg_indexes
WHERE indexname LIKE '%total%' ORDER BY tablename;
```

From an app, do the same in two steps: read the list first, then send each statement by itself, without a
transaction around them.

## At set times

People often put `VACUUM` into a function to start it from a timer. A shell script with `vacuumdb` or `psql -c` does not have
the problem. Give each statement a `-c` of its own, because several in one `-c` run as one transaction. Autovacuum also does this work on its own. If one table grows too fast for it, change the settings of
that table:

```sql works
ALTER TABLE orders SET (autovacuum_vacuum_scale_factor = 0.02);
```

## A procedure is no way out

A procedure can use `COMMIT`, so it looks like it could. But the call itself is still running, and the answer is the
same:

```sql setup
CREATE PROCEDURE clean_up() LANGUAGE plpgsql AS $$
BEGIN
  COMMIT;
  VACUUM orders;
END $$;
```

```sql fails
CALL clean_up();
```

If you only need the statistics for the planner, `ANALYZE` is allowed in a function.

```sql works
DO $$
BEGIN
  ANALYZE orders;
END $$;
```
