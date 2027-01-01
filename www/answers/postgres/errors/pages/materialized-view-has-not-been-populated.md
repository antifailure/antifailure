---
title: materialized view "sales_by_day" has not been populated
description: The view was made without data, for example by a restore. Refresh it once in the normal way, because CONCURRENTLY needs one that is filled.
message: materialized view "%s" has not been populated
kind: query
related: cannot-change-materialized-view, canceling-statement-due-to-lock-timeout
---
**The materialized view exists, but it was never filled or was emptied on purpose, so there is nothing to read.** Run `REFRESH MATERIALIZED VIEW` once, without
`CONCURRENTLY`.

```sql setup
CREATE TABLE sales (day date, total integer);
INSERT INTO sales VALUES ('2026-03-01', 5), ('2026-03-01', 7), ('2026-03-02', 4);
CREATE MATERIALIZED VIEW sales_by_day AS
  SELECT day, sum(total) AS total FROM sales GROUP BY day WITH NO DATA;
```

```sql fails
SELECT * FROM sales_by_day;
```

```sql works
REFRESH MATERIALIZED VIEW sales_by_day;
SELECT * FROM sales_by_day ORDER BY day;
```

## An empty result is something else

A view that was filled and found no rows gives no error. Reading is only refused until a refresh has filled the view. So the message protects
you from reading "no sales" where "not known yet" is the truth.

```sql works
SELECT matviewname, ispopulated FROM pg_matviews ORDER BY matviewname;
```

## How a view gets into this state

- A migration made it `WITH NO DATA`, to be quick, and the refresh that should follow was forgotten.
- Somebody restored only the structure of a database. A restore fills the views at the end, so one that was stopped early leaves
  them empty too.
- Somebody ran `REFRESH ... WITH NO DATA`, which empties a view on purpose:

```sql works
REFRESH MATERIALIZED VIEW sales_by_day WITH NO DATA;
```

```sql fails
SELECT count(*) FROM sales_by_day;
```

## Keep it readable later on

After the first fill, use `CONCURRENTLY`. A plain refresh locks out everybody who wants to read until it is done. `CONCURRENTLY`
needs a unique index:

```sql works
REFRESH MATERIALIZED VIEW sales_by_day;
CREATE UNIQUE INDEX ON sales_by_day (day);
REFRESH MATERIALIZED VIEW CONCURRENTLY sales_by_day;
```
