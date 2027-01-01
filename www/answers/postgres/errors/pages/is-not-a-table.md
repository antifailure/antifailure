---
title: "paid_orders" is not a table
description: The name belongs to a view, an index or something else, and the statement is for another kind of object. How to see what it is.
message: "%s" is not a table | "%s" is not a view | "%s" is not a materialized view | "%s" is not an index | "%s" is not a sequence | ALTER action %s cannot be performed on relation "%s"
kind: migration
related: relation-already-exists, cannot-copy-from-view, cannot-drop-columns-from-view
---
**The name exists, but it is another kind of thing than your statement is for.** Look up what it is, and use the command for that kind. `IF EXISTS` does not help, because the name does exist.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text, total integer);
CREATE VIEW paid_orders AS SELECT id, total FROM orders WHERE status = 'paid';
CREATE MATERIALIZED VIEW order_totals AS SELECT sum(total) AS total FROM orders;
```

```sql fails
DROP TABLE IF EXISTS paid_orders;
```

```sql fails
DROP VIEW order_totals;
```

The hint gives the right command in both cases.

## What is it

```sql works
SELECT relname, CASE relkind
    WHEN 'r' THEN 'table' WHEN 'p' THEN 'partitioned table' WHEN 'v' THEN 'view'
    WHEN 'm' THEN 'materialized view' WHEN 'i' THEN 'index' WHEN 'S' THEN 'sequence'
    WHEN 'f' THEN 'foreign table' ELSE relkind::text END AS kind
FROM pg_class WHERE relname IN ('orders', 'paid_orders', 'order_totals', 'orders_pkey')
ORDER BY relname;
```

```sql works
DROP VIEW IF EXISTS paid_orders;
DROP MATERIALIZED VIEW IF EXISTS order_totals;
```

## ALTER TABLE on a view

Here the message has other words, and `DETAIL` tells you the kind:

```sql setup
CREATE VIEW open_orders AS SELECT id, total FROM orders WHERE status = 'open';
```

```sql fails
ALTER TABLE open_orders ADD COLUMN note text;
```

A view has no columns of its own. Add the column to the table, then give the view a new query with the column at the end:

```sql works
ALTER TABLE orders ADD COLUMN note text;
CREATE OR REPLACE VIEW open_orders AS SELECT id, total, note FROM orders WHERE status = 'open';
```

## Other kinds

```sql fails
DROP INDEX orders;
DROP SEQUENCE orders;
DROP MATERIALIZED VIEW open_orders;
```

## When a table becomes a view

This is how the message gets into a migration that worked before. Somebody split a table in two and left a view with the old name, so that the app goes on working. Old migrations and clean up scripts still say `TABLE`:

```sql fails
TRUNCATE open_orders;
```

Name the real table there:

```sql works
TRUNCATE orders;
```
