---
title: invalid input syntax for type integer: "abc"
description: Postgres got text where it needs a number, very often an empty string from a form. How to turn it into null and how to find the bad rows.
message: invalid input syntax for type integer: "%s" | invalid input syntax for type bigint: "%s" | invalid input syntax for type smallint: "%s" | invalid input syntax for type numeric: "%s" | invalid input syntax for type double precision: "%s"
kind: data
related: value-is-out-of-range-for-type-integer, invalid-input-syntax-for-type-uuid, invalid-input-syntax-for-type-boolean, malformed-array-literal
---
**The text in quotes at the end of the message is not a number that this type can read.** If the quotes are empty,
your app sent an empty string. Send `null` instead, or turn it into `null` in SQL with `NULLIF`.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, stock integer);
```

```sql fails
INSERT INTO products VALUES (1, '');
```

```sql works
INSERT INTO products VALUES (1, NULLIF('', '')::integer);
```

## A decimal point is not allowed either

An `integer` does not read `12.0`, although the value is whole. Go through `numeric`, which also rounds:

```sql fails
SELECT '12.0'::integer;
```

```sql works
SELECT '12.0'::numeric::integer AS whole, '12.5'::numeric::integer AS rounded;
```

A `numeric` reads the point, but no comma. A comma between thousands stops it as well:

```sql fails
SELECT '1,250.00'::numeric;
```

```sql works
SELECT replace('1,250.00', ',', '')::numeric;
```

## Find the bad rows before you change a column

One bad row stops the whole conversion. This pattern keeps the rows that are not whole numbers:

```sql setup
CREATE TABLE imports (line integer, amount text);
INSERT INTO imports VALUES (1, '100'), (2, 'n/a'), (3, ' 7 '), (4, '');
```

```sql fails
ALTER TABLE imports ALTER COLUMN amount TYPE integer USING amount::integer;
```

```sql works
SELECT line, amount FROM imports WHERE amount !~ '^\s*[+-]?\d+\s*$';
```

Line 3 has spaces around the number and is fine. From Postgres 16 on, you can ask Postgres itself:

```sql works from=16
SELECT line, amount FROM imports WHERE NOT pg_input_is_valid(amount, 'integer');
```

In a web app, `"undefined"` or `"NaN"` in the message means that JavaScript made a string of a value that was never
there. The mistake is where the query gets its values, not in the table.
