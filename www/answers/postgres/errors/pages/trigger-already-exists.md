---
title: trigger "set_updated_at" for relation "orders" already exists
description: A table can have only one trigger with this name. CREATE OR REPLACE TRIGGER makes the migration safe to run twice.
message: trigger "%s" for relation "%s" already exists
kind: migration
related: trigger-or-policy-does-not-exist, policy-already-exists
---
**The table has a trigger with this name already. Write `CREATE OR REPLACE TRIGGER`, and the new one takes its
place.** All versions from Postgres 14 on know it. Changing only the function needs no change to the trigger at all.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text, updated_at timestamptz);
INSERT INTO orders VALUES (1, 'open', NULL);
CREATE FUNCTION set_updated_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END $$;
CREATE TRIGGER set_updated_at BEFORE UPDATE ON orders
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
```

```sql fails
CREATE TRIGGER set_updated_at BEFORE UPDATE ON orders
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION set_updated_at();
```

```sql works
CREATE OR REPLACE TRIGGER set_updated_at BEFORE UPDATE ON orders
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION set_updated_at();
```

## Check which one is there

```sql works
SELECT tgname, pg_get_triggerdef(oid) AS definition
FROM pg_trigger WHERE tgrelid = 'orders'::regclass AND NOT tgisinternal;
```

## Only the function changed

A trigger points at a function. When you replace the function, the trigger uses the new one from then on. So most
migrations need only this:

```sql works
CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := date_trunc('second', now());
  RETURN NEW;
END $$;
```

## The name is free on other tables

Unlike an index, a trigger only has to have its own name within one table. You can use `set_updated_at` everywhere:

```sql works
CREATE TABLE invoices (LIKE orders);
CREATE TRIGGER set_updated_at BEFORE UPDATE ON invoices
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
```

## If you cannot replace it

`OR REPLACE` does not work for a constraint trigger. Drop and create that one inside one transaction, so that no write
slips in between without it. Dropping a trigger locks the table for reads and writes until the commit.
