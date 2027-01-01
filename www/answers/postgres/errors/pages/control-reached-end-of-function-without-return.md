---
title: control reached end of function without RETURN
description: One way through the function ends without a RETURN. Often an IF without ELSE, a loop that found nothing, or an exception block that swallows.
message: control reached end of function without RETURN | control reached end of trigger procedure without RETURN
kind: query
related: return-cannot-have-a-parameter, case-not-found, query-has-no-destination-for-result-data
---
**The function promised a value and came to its end without giving one.** Some case has no `RETURN`, most often an `IF` without an `ELSE`. Put a last `RETURN` at the bottom,
or raise an error of your own there.

```sql setup
CREATE FUNCTION discount(total integer) RETURNS integer LANGUAGE plpgsql AS $$
BEGIN
  IF total > 100 THEN
    RETURN 10;
  ELSIF total > 50 THEN
    RETURN 5;
  END IF;
END $$;
```

```sql works
SELECT discount(120);
```

```sql fails
SELECT discount(20);
```

Postgres did not warn when the function was made, so it can be wrong for a long time until somebody buys for 20.

```sql works
CREATE OR REPLACE FUNCTION discount(total integer) RETURNS integer LANGUAGE plpgsql AS $$
BEGIN
  IF total > 100 THEN
    RETURN 10;
  ELSIF total > 50 THEN
    RETURN 5;
  END IF;
  RETURN 0;
END $$;
SELECT discount(20);
```

## An exception block that only writes a message

After the handler, the function goes on behind the block, and there is no `RETURN` any more:

```sql setup
CREATE FUNCTION to_number_or_null(value text) RETURNS integer LANGUAGE plpgsql AS $$
BEGIN
  RETURN value::integer;
EXCEPTION WHEN invalid_text_representation THEN
  RAISE NOTICE 'not a number: %', value;
END $$;
```

```sql fails
SELECT to_number_or_null('abc');
```

Add `RETURN NULL;` below the notice.

## In a trigger

A trigger function has to return something too, even an `AFTER` trigger, where the value is ignored. There the message has a few other words:

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY);
CREATE FUNCTION log_order() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE 'order %', NEW.id; END $$;
CREATE TRIGGER log_order AFTER INSERT ON orders FOR EACH ROW EXECUTE FUNCTION log_order();
```

```sql fails
INSERT INTO orders VALUES (1);
```

```sql works
CREATE OR REPLACE FUNCTION log_order() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE 'order %', NEW.id; RETURN NEW; END $$;
INSERT INTO orders VALUES (1);
```

In a `BEFORE` trigger, be careful with the quick `RETURN NULL`. It ends the error and silently drops the row.
