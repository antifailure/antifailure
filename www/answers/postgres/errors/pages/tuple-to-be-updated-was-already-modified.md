---
title: tuple to be updated was already modified by an operation triggered by the current command
description: A BEFORE trigger changed the same row that the statement is about to change. How to write a soft delete or a counter that does not do that.
message: tuple to be updated was already modified by an operation triggered by the current command | tuple to be deleted was already modified by an operation triggered by the current command
kind: query
related: trigger-already-exists, cannot-alter-table-because-it-is-being-used-by-active-queries
---
**A `BEFORE` trigger ran its own `UPDATE` on the row that your statement was about to change or delete.** Postgres cannot do both, so it stops. Change `NEW` in the trigger, return `NULL`, or use an `AFTER` trigger.

## To change a value of the same row

This trigger should remove spaces around a name. It sends an `UPDATE` for the row that is being updated:

```sql setup
CREATE TABLE tags (id integer PRIMARY KEY, name text);
INSERT INTO tags VALUES (1, 'urgent');
CREATE FUNCTION trim_name() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF pg_trigger_depth() = 1 THEN
    UPDATE tags SET name = trim(NEW.name) WHERE id = NEW.id;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER trim_name BEFORE UPDATE ON tags FOR EACH ROW EXECUTE FUNCTION trim_name();
```

```sql fails
UPDATE tags SET name = ' later ' WHERE id = 1;
```

`NEW` is the row as it will be stored. Change it there, and no second statement is needed:

```sql works
CREATE OR REPLACE FUNCTION trim_name() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.name := trim(NEW.name);
  RETURN NEW;
END $$;
UPDATE tags SET name = ' later ' WHERE id = 1;
SELECT id, length(name) FROM tags;
```

## The soft delete

The trigger should mark the row and keep it. But it also lets the delete go on, and the message says "deleted" here:

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, deleted boolean DEFAULT false);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
CREATE FUNCTION mark_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE users SET deleted = true WHERE id = OLD.id;
  RETURN OLD;
END $$;
CREATE TRIGGER mark_deleted BEFORE DELETE ON users FOR EACH ROW EXECUTE FUNCTION mark_deleted();
```

```sql fails
DELETE FROM users WHERE id = 1;
```

`RETURN OLD` means "go on and delete". `RETURN NULL` means "leave this row alone":

```sql works
CREATE OR REPLACE FUNCTION mark_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE users SET deleted = true WHERE id = OLD.id;
  RETURN NULL;
END $$;
DELETE FROM users WHERE id = 1;
SELECT * FROM users ORDER BY id;
```

The answer is now `DELETE 0`, because no row was deleted. Some libraries take that as a failure.

## The counter

Here the way is longer, and it is harder to see. Deleting an order first deletes its lines, and each line updates the order:

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, line_count integer DEFAULT 0);
CREATE TABLE order_lines (id integer PRIMARY KEY, order_id integer);
INSERT INTO orders VALUES (1, 1);
INSERT INTO order_lines VALUES (10, 1);
CREATE FUNCTION count_lines() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE orders SET line_count = line_count - 1 WHERE id = OLD.order_id;
  RETURN OLD;
END $$;
CREATE TRIGGER count_lines AFTER DELETE ON order_lines FOR EACH ROW EXECUTE FUNCTION count_lines();
CREATE FUNCTION delete_lines() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  DELETE FROM order_lines WHERE order_id = OLD.id;
  RETURN OLD;
END $$;
CREATE TRIGGER delete_lines BEFORE DELETE ON orders FOR EACH ROW EXECUTE FUNCTION delete_lines();
```

```sql fails
DELETE FROM orders WHERE id = 1;
```

Let the trigger run after the order is gone. Then the counter finds no row and does nothing:

```sql works
DROP TRIGGER delete_lines ON orders;
CREATE TRIGGER delete_lines AFTER DELETE ON orders FOR EACH ROW EXECUTE FUNCTION delete_lines();
DELETE FROM orders WHERE id = 1;
SELECT count(*) FROM order_lines;
```

A foreign key with `ON DELETE CASCADE` does the same without a function.
