---
title: cannot drop columns from view
description: CREATE OR REPLACE VIEW can only add columns at the end. How to rename, remove or change a column without losing the rights on the view.
message: cannot drop columns from view | cannot change name of view column "%s" to "%s" | cannot change data type of view column "%s" from %s to %s
kind: migration
related: cannot-alter-type-of-a-column-used-by-a-view, cannot-drop-because-other-objects-depend-on-it, cannot-change-return-type-of-existing-function
---
**`CREATE OR REPLACE VIEW` must keep all old columns, with the same names and types and in the same order. It can only add new ones at the
end.** For anything else, drop the view and create it again in one transaction.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, email text, phone text);
CREATE ROLE reporting;
CREATE VIEW contacts AS SELECT id, name, email FROM users;
GRANT SELECT ON contacts TO reporting;
```

```sql fails
CREATE OR REPLACE VIEW contacts AS SELECT id, name FROM users;
```

## The confusing one

Put a new column in the middle, and the message speaks of a new name that you never gave:

```sql fails
CREATE OR REPLACE VIEW contacts AS SELECT id, name, phone, email FROM users;
```

Postgres compares by position. The third column was `email` and is now `phone`. At the end it works:

```sql works
CREATE OR REPLACE VIEW contacts AS SELECT id, name, email, phone FROM users;
```

This also happens with `SELECT *` over a table that got a new column, when something else comes after the star.

## Another type

```sql fails
CREATE OR REPLACE VIEW contacts AS SELECT id::bigint, name, email, phone FROM users;
```

If the new type is not needed, cast back to the old one. Otherwise build the view again.

## Drop and create

The rights are lost with the old view, so give them again before the `COMMIT`:

```sql works
BEGIN;
DROP VIEW contacts;
CREATE VIEW contacts AS SELECT id::bigint, name FROM users;
GRANT SELECT ON contacts TO reporting;
COMMIT;
```

If other views use this one, the `DROP` is refused and names them. Put them into the same transaction. Do not use `CASCADE`, which
deletes them without making them again.

Only the name should change? There is a statement for that, and views that use the column follow along:

```sql works
ALTER VIEW contacts RENAME COLUMN name TO full_name;
```
