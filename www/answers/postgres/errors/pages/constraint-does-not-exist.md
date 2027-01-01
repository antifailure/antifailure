---
title: constraint "users_email_unique" of relation "users" does not exist
description: DROP CONSTRAINT got a name that this table does not have. How to find the real name, and what to do when it is an index instead.
message: constraint "%s" of relation "%s" does not exist
kind: migration
related: constraint-already-exists, cannot-drop-because-it-is-required
---
**The table has no constraint with this name. It probably has another name in this database.** List the constraints of
the table and use the name that you find. Do not just add `IF EXISTS`, or the old rule stays without a word.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, email text UNIQUE, "teamId" integer);
CREATE UNIQUE INDEX users_team_unique ON users ("teamId");
```

```sql fails
ALTER TABLE users DROP CONSTRAINT users_email_unique;
```

## Find the real name

```sql works
SELECT conname, pg_get_constraintdef(oid) AS rule
FROM pg_constraint WHERE conrelid = 'users'::regclass ORDER BY conname;
```

If you give no name, Postgres makes one from the table, the column and an ending such as `_key`, `_fkey` or `_check`.
Many tools use their own pattern instead. So a table that was made by hand and one that was made by a tool have
different names for the same rule. From Postgres 18 on, `NOT NULL` is in this list as well.

```sql works
ALTER TABLE users DROP CONSTRAINT users_email_key;
```

## IF EXISTS hides the mistake

```sql works
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_email_unique;
```

Only a notice, and the migration counts as done. If the rule had another name, it is still there.

## When it is only an index

`users_team_unique` stops duplicates too, but it was made with `CREATE UNIQUE INDEX`. So it is no constraint:

```sql fails
ALTER TABLE users DROP CONSTRAINT users_team_unique;
```

```sql works
DROP INDEX users_team_unique;
```

## Capital letters

Postgres turns a name without quotes into small letters. A constraint that a tool made as `"FK_users_team"` can only be
dropped with the quotes. The error shows you what Postgres looked for, so compare it letter by letter.
