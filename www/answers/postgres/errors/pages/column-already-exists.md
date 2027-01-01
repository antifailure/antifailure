---
title: column "email" of relation "users" already exists
description: The table has a column with this name. What ADD COLUMN IF NOT EXISTS does and does not check, and why a whole ALTER TABLE was undone.
message: column "%s" of relation "%s" already exists | column name "%s" conflicts with a system column name
kind: migration
related: relation-already-exists, constraint-already-exists
---
**The table already has a column with this name, so there is nothing to add.** Check that it has the type you want.
If it does, mark the migration as done or use `IF NOT EXISTS`. If not, change the type instead of adding a column.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, email varchar(20));
```

```sql fails
ALTER TABLE users ADD COLUMN age integer, ADD COLUMN email text;
```

`age` was not the problem, but it is not there either. One `ALTER TABLE` does all of its changes or none:

```sql works
SELECT column_name, data_type, character_maximum_length FROM information_schema.columns
WHERE table_name = 'users' ORDER BY ordinal_position;
```

## Add it only when it is missing

```sql works
ALTER TABLE users ADD COLUMN IF NOT EXISTS age integer, ADD COLUMN IF NOT EXISTS email text;
```

The notice is easy to miss, and it says nothing about the type. `email` still takes only 20 characters. If your code
expects `text`, say so:

```sql works
ALTER TABLE users ALTER COLUMN email TYPE text;
```

## A rename can hit it too

```sql fails
ALTER TABLE users RENAME COLUMN name TO email;
```

There is no `IF NOT EXISTS` for a rename. Decide which of the two columns stays, and copy the values before you drop
the other one. A dropped column takes its data with it.

## How it gets into a migration

- The column was added by hand in production to stop a problem, and the migration came later.
- Two branches each added it, and both were merged.
- The migration has two steps without a transaction. The first step worked, the second failed, and now it runs again.

## Names that every table has

Each table has a few hidden columns, such as `xmin`, `ctid` and `tableoid`. You cannot use those names:

```sql fails
ALTER TABLE users ADD COLUMN xmin integer;
```

Here only another name helps:

```sql works
ALTER TABLE users ADD COLUMN x_min integer;
```
