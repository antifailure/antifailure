---
title: stack depth limit exceeded
description: A function or trigger calls itself without an end. Why raising max_stack_depth does not help, and how to stop a trigger from firing itself.
message: stack depth limit exceeded
kind: query
related: tuple-to-be-updated-was-already-modified, record-has-no-field, trigger-functions-can-only-be-called-as-triggers
---
**Mostly something calls itself again and again, such as a trigger that updates its own table.** The hint talks about `max_stack_depth`, but a call without an end
fills any limit. Find the circle. `CONTEXT` shows the same lines over and over.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, changed integer DEFAULT 0);
INSERT INTO users VALUES (1, 'Ada');

CREATE FUNCTION count_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE users SET changed = changed + 1 WHERE id = NEW.id;
  RETURN NULL;
END $$;
CREATE TRIGGER count_change AFTER UPDATE ON users FOR EACH ROW EXECUTE FUNCTION count_change();
```

```sql setup hidden
\set SHOW_CONTEXT never
```

The update fires the trigger, the trigger updates the table, and that fires the trigger again:

```sql fails
UPDATE users SET name = 'Ada L.' WHERE id = 1;
```

The very long `CONTEXT` is left out here.

## Change the row before it is saved

A `BEFORE` trigger can change `NEW`. It needs no second update, so there is no circle:

```sql works
DROP TRIGGER count_change ON users;
CREATE OR REPLACE FUNCTION count_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.changed := OLD.changed + 1;
  RETURN NEW;
END $$;
CREATE TRIGGER count_change BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION count_change();
UPDATE users SET name = 'Ada L.' WHERE id = 1 RETURNING *;
```

## Two tables that update each other

There, `NEW` is not enough. Let the trigger only fire when the column that matters has really changed. The second round then changes nothing, and the
circle ends:

```sql works
CREATE TABLE a (id integer PRIMARY KEY, price integer);
CREATE TABLE b (id integer PRIMARY KEY, price integer);
CREATE FUNCTION to_other() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE format('UPDATE %I SET price = $1 WHERE id = $2', TG_ARGV[0]) USING NEW.price, NEW.id;
  RETURN NULL;
END $$;
CREATE TRIGGER a_to_b AFTER UPDATE ON a FOR EACH ROW WHEN (OLD.price IS DISTINCT FROM NEW.price) EXECUTE FUNCTION to_other('b');
CREATE TRIGGER b_to_a AFTER UPDATE ON b FOR EACH ROW WHEN (OLD.price IS DISTINCT FROM NEW.price) EXECUTE FUNCTION to_other('a');
INSERT INTO a VALUES (1, 10);
INSERT INTO b VALUES (1, 10);
UPDATE a SET price = 12 WHERE id = 1;
SELECT a.price AS a, b.price AS b FROM a JOIN b USING (id);
```

## A very long statement or value

Code can also build something that is nested too deep, with no circle at all. A formula with 50,000 times `+` does it, and so does this JSON:

```sql fails
SELECT (repeat('[', 100000) || repeat(']', 100000))::json;
```

Here the repair is in the code that made it. For a long sum, send the numbers as one array and use `sum`.

## A function that is meant to call itself

It needs a case where it stops. For a tree, a `WITH RECURSIVE` query is mostly better, because it uses no stack for each level. A tree with a circle in the
data then runs on without this error, so tell it to stop with a `CYCLE` clause.
