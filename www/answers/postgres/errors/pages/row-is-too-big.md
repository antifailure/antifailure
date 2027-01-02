---
title: row is too big: size 9632, maximum size 8160
description: Why 1,200 bigint readings can be too wide for one row even when a much longer text value fits.
message: row is too big: size %zu, maximum size %zu
kind: data
related: tables-can-have-at-most-1600-columns, index-row-size-exceeds-maximum
---
**The row must fit on one database page, usually 8 kB.** Postgres can move long text out of the row, but not these
fixed-size sensor readings. Store readings in a separate table with one row per sensor and measurement.

Postgres lets you make such a table. The error comes with the data:

```sql setup
SELECT format('CREATE TABLE readings (id integer, %s)', string_agg(format('sensor_%s bigint', n), ', '))
FROM generate_series(1, 1200) n \gexec
```

```sql fails
SELECT format('INSERT INTO readings VALUES (1, %s)', string_agg('7', ', '))
FROM generate_series(1, 1200) n \gexec
```

1200 numbers of 8 bytes each are more than a page. An empty column takes almost no room, so rows with a few values are accepted.
The table works for a long time, until one row has nearly everything:

```sql works
INSERT INTO readings (id, sensor_1, sensor_2) VALUES (1, 7, 7);
```

## One long text is fine

```sql works
CREATE TABLE notes (id integer, body text);
INSERT INTO notes SELECT 1, string_agg(md5(n::text), '') FROM generate_series(1, 10000) n;
SELECT id, length(body), pg_column_size(notes.*) > 8160 AS more_than_a_page FROM notes;
```

Postgres moves long values into a side table and leaves only a short pointer in the row. With several hundred long texts in one row, the
pointers alone fill the page, and you are back at the same error.

## One row for each reading

With a row per sensor, all 1,200 readings fit. Adding a sensor no longer means adding a column:

```sql works
CREATE TABLE sensor_readings (reading_id integer, sensor integer, value bigint, PRIMARY KEY (reading_id, sensor));
INSERT INTO sensor_readings SELECT 1, n, 7 FROM generate_series(1, 1200) n;
```

## Or one jsonb column

A `jsonb` value counts as one long value, so it can be moved out as a whole:

```sql works
CREATE TABLE readings_json (id integer, sensors jsonb);
INSERT INTO readings_json
SELECT 1, jsonb_object_agg('sensor_' || n, 7) FROM generate_series(1, 1200) n;
```

## Or smaller types

A table can have 1600 columns at most. With 4 bytes each, even that many numbers fit into one page:

```sql works
SELECT format('CREATE TABLE small_readings (%s)', string_agg(format('sensor_%s integer', n), ', '))
FROM generate_series(1, 1600) n \gexec
SELECT format('INSERT INTO small_readings VALUES (%s)', string_agg('7', ', '))
FROM generate_series(1, 1600) n \gexec
```

So if every reading is between -2147483648 and 2147483647, `integer` in place of `bigint` is enough. Changing the type writes the whole table
again.
