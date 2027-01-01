---
title: null values cannot be formatted as an SQL identifier
description: format() with %I got null where the name of a table or column should be. Which variable is empty, and why quote_ident hides the problem.
message: null values cannot be formatted as an SQL identifier
kind: query
related: too-few-arguments-for-format, query-string-argument-of-execute-is-null, null-value-not-allowed-for-object-key
---
**`%I` in `format` stands for a name, and the variable that should hold the name is empty.** Find out why the name is missing. Usually a
lookup in the catalog found nothing.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY);
CREATE FUNCTION count_rows(wanted text) RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE found_name text; result bigint;
BEGIN
  SELECT tablename INTO found_name FROM pg_tables WHERE tablename = wanted;
  EXECUTE format('SELECT count(*) FROM %I', found_name) INTO result;
  RETURN result;
END $$;
```

```sql fails
SELECT count_rows('Orders');
```

The table is called `orders`, with a small letter, so the lookup gave nothing. `CONTEXT` shows the line of the function, which helps
when a statement has several names.

## Say it yourself

A clear message at the place of the mistake is worth more than this one:

```sql works
CREATE OR REPLACE FUNCTION count_rows(wanted regclass) RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE result bigint;
BEGIN
  EXECUTE format('SELECT count(*) FROM %s', wanted) INTO result;
  RETURN result;
END $$;
DROP FUNCTION count_rows(text);
SELECT count_rows('orders');
```

With `regclass`, Postgres looks the table up itself. A wrong name fails at the call and says which name it was. It is also
quoted where needed, so `%s` is right here and `%I` would quote it twice.

## Why it stops here at all

The other two placeholders accept an empty value. `%s` writes nothing and `%L` writes the word `NULL`:

```sql works
SELECT format('[%s] [%L]', NULL, NULL);
```

And `quote_ident` gives `null` back. With `||`, the whole statement becomes `null` then:

```sql works
SELECT 'SELECT count(*) FROM ' || quote_ident(NULL) IS NULL AS all_gone;
```
