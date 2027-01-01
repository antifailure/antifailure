---
title: trigger "set_updated_at" for table "invoices" does not exist
description: DROP TRIGGER and DROP POLICY need the right table as well as the right name. How to find where a trigger or policy really is.
message: trigger "%s" for table "%s" does not exist | policy "%s" for table "%s" does not exist
kind: migration
related: trigger-already-exists, policy-already-exists
---
**This table has no trigger or policy with this name. Both belong to one table, so the name can be right and the table
wrong.** Look up on which table it is, then name that table in the `DROP`.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, updated_at timestamptz);
CREATE TABLE invoices (id integer PRIMARY KEY, updated_at timestamptz);
CREATE FUNCTION touch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END $$;
CREATE TRIGGER set_updated_at BEFORE UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION touch();
CREATE POLICY only_mine ON orders USING (true);
```

```sql fails
DROP TRIGGER set_updated_at ON invoices;
```

```sql fails
DROP POLICY only_mine ON invoices;
```

## Find the table

```sql works
SELECT tgrelid::regclass AS table_name, tgname FROM pg_trigger WHERE NOT tgisinternal;
SELECT schemaname, tablename, policyname FROM pg_policies;
```

`NOT tgisinternal` leaves out the triggers that Postgres makes for foreign keys. You never drop those by hand.

```sql works
DROP TRIGGER set_updated_at ON orders;
DROP POLICY only_mine ON orders;
```

## The table was replaced

This is a common way to lose them. A migration makes a new table, copies the rows, drops the old table and renames
the new one. The triggers and policies went away with the old table. `LIKE ... INCLUDING ALL` does not copy them:

```sql works
CREATE TRIGGER set_updated_at BEFORE UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION touch();
CREATE TABLE orders_new (LIKE orders INCLUDING ALL);
SELECT count(*) AS triggers_on_the_copy FROM pg_trigger WHERE tgrelid = 'orders_new'::regclass;
```

So if the message surprises you, first ask whether the trigger should be there. Nothing else tells you that
`updated_at` is no longer filled.

## When it may be missing

`DROP TRIGGER IF EXISTS` and `DROP POLICY IF EXISTS` turn the error into a notice. That is right for a script that runs
twice, and wrong for one where the name could have a typing mistake.
