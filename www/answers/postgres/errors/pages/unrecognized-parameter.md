---
title: unrecognized parameter "autovacuum_scale_factor"
description: A name in WITH or ALTER TABLE SET is no storage parameter. How to get the right name, and why some settings do not work per table.
message: unrecognized parameter "%s" | cannot specify storage parameters for a partitioned table
kind: setting
related: cannot-be-executed-from-a-function, is-not-a-table
---
**The name in the brackets is not a setting that a table can have.** Mostly a part of the name is missing. Many settings for autovacuum exist for the whole server and for one table, but the names must be written in full.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
```

```sql fails
ALTER TABLE orders SET (autovacuum_scale_factor = 0.02);
```

There are two such settings, one for `VACUUM` and one for `ANALYZE`, so the name has to say which:

```sql works
ALTER TABLE orders SET (autovacuum_vacuum_scale_factor = 0.02, autovacuum_analyze_scale_factor = 0.01);
SELECT relname, reloptions FROM pg_class WHERE relname = 'orders';
```

Read `reloptions` after each change. It shows what is really set, and it is empty when nothing is.

## Find the name

All settings that start with `autovacuum` are in `pg_settings`. Most of them, but not all, can be set for one table:

```sql works
SELECT name, setting FROM pg_settings WHERE name LIKE 'autovacuum_vacuum%' ORDER BY name;
```

Settings such as `autovacuum_naptime` belong to the whole server and give the same error:

```sql fails
ALTER TABLE orders SET (autovacuum_naptime = 30);
```

## An index has other ones

`fillfactor` is for both, but a table does not know `deduplicate_items`, and a `hash` index does not either:

```sql fails
CREATE INDEX orders_total ON orders USING hash (total) WITH (deduplicate_items = off);
```

```sql works
CREATE INDEX orders_total ON orders USING btree (total) WITH (deduplicate_items = off);
```

## A partitioned table

It stores no rows, so it has no storage to set:

```sql fails
CREATE TABLE events (id integer, day date) PARTITION BY RANGE (day) WITH (fillfactor = 70);
```

Postgres 15 says `unrecognized parameter "fillfactor"` here, which sends you looking for a typing error that is not there. Set it on each partition. New partitions do not get it from the others, so add it to the script that makes them:

```sql works
CREATE TABLE events (id integer, day date) PARTITION BY RANGE (day);
CREATE TABLE events_2026 PARTITION OF events
  FOR VALUES FROM ('2026-01-01') TO ('2027-01-01') WITH (fillfactor = 70);
```
