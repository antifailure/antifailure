---
title: column "price" cannot be cast automatically to type integer
description: Postgres has no automatic way from the old type to the new one. How to write USING, how to find rows that do not fit, and which changes lose data silently.
message: column "%s" cannot be cast automatically to type %s | result of USING clause for column "%s" cannot be cast automatically to type %s
kind: migration
related: default-for-column-cannot-be-cast-automatically, cannot-alter-type-of-a-column-used-by-a-view, foreign-key-constraint-cannot-be-implemented
---
**Postgres will not guess how to turn the old values into the new type. Tell it with `USING`.** The hint shows the simplest
form, but look at the values first. One that does not fit stops the whole change.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, price text, in_stock integer);
INSERT INTO products VALUES (1, '250', 1), (2, '1,200', 0), (3, '', 1);
```

```sql fails
ALTER TABLE products ALTER COLUMN price TYPE integer;
```

This does not depend on the rows. You get it for an empty table too, so a test database shows it.

## Find the values that do not fit

What the hint suggests would stop at the first row that is not a number. List them all:

```sql works
SELECT id, price FROM products WHERE price !~ '^-?[0-9]+$';
```

## Say how to convert them

`USING` takes any expression over the row. Here it removes the comma and turns an empty text into `NULL`:

```sql works
ALTER TABLE products ALTER COLUMN price TYPE integer
  USING nullif(replace(price, ',', ''), '')::integer;
SELECT id, price FROM products ORDER BY id;
```

Decide what an empty text means before you copy this. `NULL` says that the price is not known. A 0 would say that it is
free.

## The result needs the right type as well

`USING` has to end in a value of the new type, or in one that Postgres converts by itself. Here a word is given for a
`boolean`:

```sql fails
ALTER TABLE products ALTER COLUMN in_stock TYPE boolean
  USING CASE in_stock WHEN 1 THEN 'yes'::text ELSE 'no' END;
```

For a number, a comparison is shorter and gives a real `boolean`:

```sql works
ALTER TABLE products ALTER COLUMN in_stock TYPE boolean USING in_stock <> 0;
```

## No message does not mean that nothing is lost

Some changes need no `USING` and still change the values. From `numeric` to `integer`, Postgres rounds. From `timestamp` to
`date`, the time is gone:

```sql works
CREATE TABLE sales (amount numeric, sold_at timestamp);
INSERT INTO sales VALUES (19.99, '2026-01-10 15:30');
ALTER TABLE sales ALTER COLUMN amount TYPE integer, ALTER COLUMN sold_at TYPE date;
SELECT * FROM sales;
```

## On a big table

A change of type with `USING` writes every row again, and nobody can read or write the table meanwhile. For a table that
is in use, add a new column, fill it in small steps and switch over.
[Change integer to bigint](/answers/postgres/change-integer-to-bigint) shows how long each way took.
