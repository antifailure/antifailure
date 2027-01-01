---
title: invalid bound specification for a range partition
description: The words after FOR VALUES do not fit the way the table is partitioned. FROM and TO are for RANGE, IN for LIST, and MODULUS for HASH. With examples.
message: invalid bound specification for a range partition | invalid bound specification for a list partition | invalid bound specification for a hash partition | FROM must specify exactly one value per partitioning column | TO must specify exactly one value per partitioning column
kind: migration
related: cannot-make-a-constraint-from-this-index, syntax-error-at-or-near, column-named-in-key-does-not-exist
---
**Each kind of partitioning has its own way to say which rows go where. `RANGE` needs `FROM ... TO`, `LIST` needs `IN`, and `HASH` needs `WITH (MODULUS, REMAINDER)`.** Look up how the
parent table is split, and use the form that fits.

```sql setup
CREATE TABLE events (id integer, country text, happened date) PARTITION BY RANGE (happened);
CREATE TABLE customers (id integer, country text) PARTITION BY LIST (country);
```

```sql works
SELECT relname, pg_get_partkeydef(oid) AS split_by FROM pg_class WHERE relkind = 'p' ORDER BY relname;
```

```sql fails
CREATE TABLE events_2026_01 PARTITION OF events FOR VALUES IN ('2026-01-01');
```

```sql fails
CREATE TABLE customers_de PARTITION OF customers FOR VALUES FROM ('DE') TO ('DF');
```

```sql works
CREATE TABLE events_2026_01 PARTITION OF events FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
CREATE TABLE customers_de PARTITION OF customers FOR VALUES IN ('DE', 'AT');
INSERT INTO events VALUES (1, 'DE', '2026-01-31');
SELECT tableoid::regclass AS stored_in, * FROM events;
```

The value after `TO` is not part of the partition. So the end of January is written as 1 February, and the next partition starts with the same date. `TO ('2026-01-31')` would leave a hole of one
day.

## Two columns in the key

Then each end needs two values, one for each column:

```sql setup
CREATE TABLE readings (sensor integer, taken date, value integer) PARTITION BY RANGE (sensor, taken);
```

```sql fails
CREATE TABLE readings_1 PARTITION OF readings FOR VALUES FROM (1) TO (2);
```

```sql works
CREATE TABLE readings_1 PARTITION OF readings FOR VALUES FROM (1, MINVALUE) TO (2, MINVALUE);
INSERT INTO readings VALUES (1, '2026-01-10', 21), (1, '2030-01-01', 22);
SELECT count(*) FROM readings_1;
```

This holds all dates of sensor 1. Postgres compares the first column, and looks at the second only if the first is equal. So two columns in a range are not a grid of sensors and months. If you want that,
split by sensor, and split each partition again by date.

## From a script

Scripts that make next month's partition build the text of this statement. If somebody changes the parent from `LIST` to `RANGE`, the script fails on the first of the month. Add a `DEFAULT` partition, and
rows have a place to go until you have repaired it. Before you can make the missing partition, you then have to move its rows out of the default one.
