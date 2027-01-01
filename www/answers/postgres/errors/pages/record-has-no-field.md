---
title: record "new" has no field "updated_at"
description: A trigger function uses a column that its table does not have. Often one function serves several tables. How to find the tables and repair it.
message: record "%s" has no field "%s"
kind: migration
related: record-is-not-assigned-yet, trigger-functions-can-only-be-called-as-triggers, stack-depth-limit-exceeded, tuple-to-be-updated-was-already-modified
---
**The function reads or writes a field that this row does not have. In a trigger, `NEW` and `OLD` have exactly the columns of the table that fired it.** Add the
column to that table, or remove the trigger from it.

```sql setup
CREATE FUNCTION set_updated_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := '2026-03-01';
  RETURN NEW;
END $$;
CREATE TABLE users (id integer PRIMARY KEY, name text, updated_at date);
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
CREATE TRIGGER touch BEFORE INSERT OR UPDATE ON users FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER touch BEFORE INSERT OR UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION set_updated_at();
```

```sql works
INSERT INTO users VALUES (1, 'Ada') RETURNING *;
```

```sql fails
INSERT INTO orders VALUES (1, 5);
```

Nobody warned you when the trigger was made. Postgres looks at the fields only when the function runs.

## Which tables use the function

```sql works
SELECT t.tgrelid::regclass AS table_name,
       EXISTS (SELECT FROM pg_attribute a WHERE a.attrelid = t.tgrelid AND a.attname = 'updated_at' AND NOT a.attisdropped) AS has_column
FROM pg_trigger t WHERE t.tgfoid = 'set_updated_at'::regproc ORDER BY 1;
```

```sql works
ALTER TABLE orders ADD COLUMN updated_at date;
INSERT INTO orders VALUES (1, 5) RETURNING *;
```

## After a column was renamed or dropped

This is how it reaches production. Postgres stops you from dropping a column that a view needs, but it does not look into a function:

```sql works
ALTER TABLE users RENAME COLUMN updated_at TO changed_at;
```

```sql fails
UPDATE users SET name = 'Ada L.' WHERE id = 1;
```

So search the functions for the name before you rename a column:

```sql works
SELECT proname FROM pg_proc WHERE prosrc ILIKE '%updated_at%' AND pronamespace = 'public'::regnamespace;
```

## A record from a query

A variable of type `record` has the columns that the query named, and no more. After `SELECT id INTO r`, there is no `r.name`. Name the column in the query.
