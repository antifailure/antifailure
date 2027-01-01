---
title: cannot refresh materialized view "public.sales_by_day" concurrently
description: A concurrent refresh needs a unique index over all rows and a view that was filled once. How to add both, and where duplicates come from.
message: cannot refresh materialized view "%s" concurrently | CONCURRENTLY cannot be used when the materialized view is not populated | new data for materialized view "%s" contains duplicate rows without any null columns
kind: query
related: could-not-create-unique-index, cannot-run-inside-a-transaction-block
---
**To refresh without blocking readers, Postgres compares old and new rows, and for that it must tell them apart.** Create a unique
index on plain columns of the materialized view, without a `WHERE`. One such index is enough.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, placed_on date, total integer);
INSERT INTO orders VALUES (1, '2026-01-10', 20), (2, '2026-01-10', 35), (3, '2026-01-11', 50);
CREATE MATERIALIZED VIEW sales_by_day AS
  SELECT placed_on, sum(total) AS total FROM orders GROUP BY placed_on;
```

```sql fails
REFRESH MATERIALIZED VIEW CONCURRENTLY sales_by_day;
```

```sql works
CREATE UNIQUE INDEX sales_by_day_key ON sales_by_day (placed_on);
REFRESH MATERIALIZED VIEW CONCURRENTLY sales_by_day;
```

An index on an expression, such as `coalesce(placed_on, '1970-01-01')`, is not accepted, although it is unique. Put the expression into
the view as a column and index that column.

## The view was never filled

After `WITH NO DATA`, there is nothing to compare with. A restore of only the structure leaves views in this state too:

```sql setup
CREATE MATERIALIZED VIEW sales_total AS SELECT 1 AS id, sum(total) AS total FROM orders WITH NO DATA;
CREATE UNIQUE INDEX sales_total_key ON sales_total (id);
```

```sql fails
REFRESH MATERIALIZED VIEW CONCURRENTLY sales_total;
```

Do it once without `CONCURRENTLY`. After that the concurrent form works:

```sql works
REFRESH MATERIALIZED VIEW sales_total;
REFRESH MATERIALIZED VIEW CONCURRENTLY sales_total;
```

To find such views:

```sql works
SELECT matviewname, ispopulated FROM pg_matviews ORDER BY matviewname;
```

## The new data has the same row twice

The index was fine when you made it, and then the data changed:

```sql setup
CREATE TABLE tags (name text, color text);
INSERT INTO tags VALUES ('urgent', 'red');
CREATE MATERIALIZED VIEW tag_list AS SELECT name, color FROM tags;
CREATE UNIQUE INDEX tag_list_key ON tag_list (name);
INSERT INTO tags VALUES ('urgent', 'red');
```

```sql fails
REFRESH MATERIALIZED VIEW CONCURRENTLY tag_list;
```

The view keeps its old rows then, and gets older with each refresh that fails. So let somebody know when the refresh fails. The repair
is in the source, or in the query of the view with `DISTINCT` or `GROUP BY`:

```sql works
DELETE FROM tags t USING tags other WHERE t.name = other.name AND t.color = other.color AND t.ctid > other.ctid;
REFRESH MATERIALIZED VIEW CONCURRENTLY tag_list;
```
