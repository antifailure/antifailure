---
title: permission denied for table orders
description: The role may not read or change this table. How to give the right for tables that exist and for new ones, and why an UPDATE needs SELECT.
message: permission denied for table %s | permission denied for view %s
kind: access
related: permission-denied-for-schema, permission-denied-for-sequence, must-be-owner-of-table
---
**The role that you are connected as has no right to do this with the table.** Give it with `GRANT`, as the owner of the table. If it is a new table, the real
mistake is that new tables do not get the rights of the old ones.

```sql setup
CREATE ROLE app;
CREATE TABLE orders (id integer PRIMARY KEY, customer text, total integer);
INSERT INTO orders VALUES (1, 'ada', 20);
SET ROLE app;
```

```sql fails
SELECT * FROM orders;
```

```sql works
RESET ROLE;
GRANT SELECT, INSERT ON orders TO app;
SET ROLE app;
SELECT * FROM orders;
```

## Each new table

`GRANT ... ON ALL TABLES` is for the tables that exist at that moment. The next migration makes a table, and the app gets the error again. Set the
rights for the future once:

```sql works
RESET ROLE;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO app;
CREATE TABLE invoices (id integer PRIMARY KEY);
SET ROLE app;
SELECT count(*) FROM invoices;
```

Such a default only counts for tables made by the role that ran the command. If your migrations use another role, run it as that one, or add `FOR ROLE`.

## An UPDATE that only has UPDATE

```sql setup
RESET ROLE;
REVOKE ALL ON orders FROM app;
GRANT UPDATE ON orders TO app;
SET ROLE app;
```

```sql fails
UPDATE orders SET total = 25 WHERE id = 1;
```

The `WHERE` reads a column, and for that the role needs `SELECT`. The message does not say which right is missing. This shows what the role has:

```sql works
SELECT privilege_type FROM information_schema.role_table_grants
WHERE table_name = 'orders' AND grantee = 'app';
```

```sql works
RESET ROLE;
GRANT SELECT ON orders TO app;
SET ROLE app;
UPDATE orders SET total = 25 WHERE id = 1;
```

## A view

A view has rights of its own. `GRANT ... ON TABLES`, as above, covers new views too. Without it, the app gets the same error with the word "view":

```sql setup
RESET ROLE;
CREATE TABLE salaries (name text, amount integer);
CREATE VIEW names AS SELECT name FROM salaries;
REVOKE ALL ON salaries, names FROM app;
SET ROLE app;
```

```sql fails
SELECT * FROM names;
```

```sql works
RESET ROLE;
GRANT SELECT ON names TO app;
SET ROLE app;
SELECT * FROM names;
```

`app` still has no right on `salaries`, and it needs none. The view reads the table with the rights of its owner. A view made
with `security_invoker` is different: there the role needs the right on the table as well.

## Who am I

Check it before you hand out rights. A wrong connection string is a common reason:

```sql works
SELECT session_user, current_user;
```

Do not make the app the owner of all tables or a superuser to get rid of this. Then it could also drop them.
