---
title: record "last_order" is not assigned yet
description: The variable was read before any query filled it, often because an IF was skipped. Why an empty result does not cause this, and how to be safe.
message: record "%s" is not assigned yet
kind: query
related: record-has-no-field, query-returned-more-than-one-row, query-has-no-destination-for-result-data
---
**A variable of type `record` has no columns until something is put into it, and here it was read before that.** Look for a way through the function that skips the
`SELECT ... INTO`.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer, total integer);
INSERT INTO orders VALUES (1, 7, 30);
CREATE FUNCTION last_total(wanted integer) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE last_order record;
BEGIN
  IF wanted IS NOT NULL THEN
    SELECT * INTO last_order FROM orders WHERE user_id = wanted ORDER BY id DESC LIMIT 1;
  END IF;
  RETURN last_order.total;
END $$;
```

```sql works
SELECT last_total(7);
```

```sql fails
SELECT last_total(NULL);
```

## An empty result is not the reason

If the query ran and found nothing, the record has its columns, and all of them are empty:

```sql works
SELECT last_total(8) IS NULL AS no_error;
```

So this error never means "no row found". For that question, ask `FOUND` right after the query.

## Give the variable a shape

With the type of a table, the variable has its columns from the start, and they are empty:

```sql works
CREATE OR REPLACE FUNCTION last_total(wanted integer) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE last_order orders;
BEGIN
  IF wanted IS NOT NULL THEN
    SELECT * INTO last_order FROM orders WHERE user_id = wanted ORDER BY id DESC LIMIT 1;
  END IF;
  RETURN last_order.total;
END $$;
SELECT last_total(NULL) IS NULL AS no_error;
```

For a single value, a plain `integer` variable is even simpler.

## In a trigger

`NEW` in a delete and `OLD` in an insert are different. They exist and are empty, so reading them gives `null`:

```sql works
CREATE FUNCTION show_old() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE NOTICE 'old total: %', OLD.total;
  RETURN NEW;
END $$;
CREATE TRIGGER show_old BEFORE INSERT ON orders FOR EACH ROW EXECUTE FUNCTION show_old();
INSERT INTO orders VALUES (2, 7, 40);
```

If one function serves several events, look at `TG_OP` before you use them.
