---
title: cannot alter type of a column used by a view or rule
description: A view, trigger, policy, generated column or function depends on the type of this column. How to drop and rebuild it in one transaction.
message: cannot alter type of a column used by a view or rule | cannot alter type of a column used by a generated column | cannot alter type of a column used in a trigger definition | cannot alter type of a column used in a policy definition | cannot alter type of a column used by a function or procedure
kind: migration
related: column-cannot-be-cast-automatically-to-type, cannot-drop-because-other-objects-depend-on-it, cannot-drop-columns-from-view
---
**Something was built for the old type of this column, and Postgres does not rebuild it for you. `DETAIL` names it.** Drop
that thing, change the type and create it again, all in one transaction. Save its definition and its rights first.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
CREATE VIEW big_orders AS SELECT id, total FROM orders WHERE total > 100;
CREATE ROLE reporting;
GRANT SELECT ON big_orders TO reporting;
```

```sql fails
ALTER TABLE orders ALTER COLUMN total TYPE bigint;
```

You see only one thing at a time. Repair it, and the next one may stop you. This lists the views that read the table.
Views that are built on those views are not in it:

```sql works
SELECT DISTINCT r.ev_class::regclass AS view_name
FROM pg_depend d
JOIN pg_rewrite r ON r.oid = d.objid
WHERE d.refobjid = 'orders'::regclass AND r.ev_class <> d.refobjid;
```

## Keep what you will need again

The definition may have changed since your migration files were written, so take it from the database. The rights are lost with the view, too. So are options such as `security_invoker`, which the definition does not show. They are in `reloptions` of `pg_class`:

```sql works
SELECT pg_get_viewdef('big_orders');
SELECT grantee, privilege_type FROM information_schema.role_table_grants
WHERE table_name = 'big_orders' AND grantee <> 'postgres';
```

## Change the type

```sql works
BEGIN;
DROP VIEW big_orders;
ALTER TABLE orders ALTER COLUMN total TYPE bigint;
CREATE VIEW big_orders AS SELECT id, total FROM orders WHERE total > 100;
GRANT SELECT ON big_orders TO reporting;
COMMIT;
```

No other session ever sees the database without the view. The table is locked until the `COMMIT`, though, and this change
of type writes every row again.

## Not only views

A trigger that names the column stops it as well:

```sql setup
CREATE FUNCTION note() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
DROP VIEW big_orders;
CREATE TRIGGER total_changed BEFORE UPDATE OF total ON orders FOR EACH ROW EXECUTE FUNCTION note();
```

```sql fails
ALTER TABLE orders ALTER COLUMN total TYPE numeric;
```

```sql setup
DROP TRIGGER total_changed ON orders;
CREATE POLICY not_free ON orders USING (total > 0);
```

A policy:

```sql fails
ALTER TABLE orders ALTER COLUMN total TYPE numeric;
```

```sql setup
DROP POLICY not_free ON orders;
ALTER TABLE orders ADD COLUMN tax bigint GENERATED ALWAYS AS (total / 5) STORED;
```

And a generated column:

```sql fails
ALTER TABLE orders ALTER COLUMN total TYPE numeric;
```

```sql setup
ALTER TABLE orders DROP COLUMN tax;
CREATE FUNCTION sum_of_orders() RETURNS numeric LANGUAGE sql
BEGIN ATOMIC
  SELECT sum(total) FROM orders;
END;
```

A function counts too when it is written with `BEGIN ATOMIC`. If its text stands between `$$`, Postgres does not know
what it reads. Then the change goes through, and the function may break later:

```sql fails
ALTER TABLE orders ALTER COLUMN total TYPE numeric;
```

Indexes, `CHECK` rules and foreign keys are not on this list. Postgres makes those again by itself.
