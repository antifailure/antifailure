---
title: cannot change materialized view "sales_by_day"
description: A materialized view cannot be changed with INSERT, UPDATE or DELETE. Change the table behind it and refresh, or use a table of your own.
message: cannot change materialized view "%s"
kind: query
related: materialized-view-has-not-been-populated, violates-check-option-for-view
---
**A materialized view is a stored copy of a query. Only `REFRESH` can change it, not `INSERT`, `UPDATE` or `DELETE`.** Change the rows in the
table behind it, and refresh the view afterwards.

```sql setup
CREATE TABLE sales (id integer PRIMARY KEY, day date, total integer);
INSERT INTO sales VALUES (1, '2026-03-01', 5), (2, '2026-03-02', 4);
CREATE MATERIALIZED VIEW sales_by_day AS SELECT day, sum(total) AS total FROM sales GROUP BY day;
```

```sql fails
DELETE FROM sales_by_day WHERE day = '2026-03-01';
```

```sql works
DELETE FROM sales WHERE day = '2026-03-01';
SELECT * FROM sales_by_day ORDER BY day;
```

The old row is still in the view. It does not follow the table by itself:

```sql works
REFRESH MATERIALIZED VIEW sales_by_day;
SELECT * FROM sales_by_day ORDER BY day;
```

A normal view is different in both ways. It always shows the current rows, and a simple one can be written to.

## If you must remove something at once

Somebody asks you to delete personal data. The table is clean, but the copy in the view stays until the next refresh. Refresh
every materialized view that reads from the table, also through another view. This finds them:

```sql works
WITH RECURSIVE readers AS (
  SELECT 'sales'::regclass::oid AS id
  UNION
  SELECT r.ev_class FROM readers
  JOIN pg_depend d ON d.refobjid = readers.id AND d.refclassid = 'pg_class'::regclass AND d.classid = 'pg_rewrite'::regclass
  JOIN pg_rewrite r ON r.oid = d.objid
)
SELECT c.oid::regclass AS view_name FROM readers JOIN pg_class c ON c.oid = readers.id WHERE c.relkind = 'm';
```

## If you want to change only some rows

Postgres always works out the whole view again. If only today is new and the rest never changes, use a table and an upsert for the
day that changed:

```sql works
CREATE TABLE daily (day date PRIMARY KEY, total bigint);
INSERT INTO daily SELECT day, sum(total) FROM sales WHERE day = '2026-03-02' GROUP BY day
ON CONFLICT (day) DO UPDATE SET total = excluded.total
RETURNING *;
```

If all sales of that day were deleted, this finds nothing to write and the old row stays. Then delete the day from `daily` yourself.
