---
title: cannot copy from view "paid_orders"
description: COPY TO reads a table and not a view. Put a query in brackets instead. The same for partitioned tables, and what to do for COPY FROM.
message: cannot copy from view "%s" | cannot copy from partitioned table "%s" | cannot copy to view "%s"
kind: query
related: permission-denied-to-copy-from-a-file, is-not-a-table
---
**`COPY name TO` only works for a real table. For a view, write a query in brackets: `COPY (SELECT ...) TO`.** This works for everything that you can
select. Since Postgres 18, a materialized view that has been filled works without brackets too.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text, total integer);
INSERT INTO orders VALUES (1, 'paid', 20), (2, 'open', 35), (3, 'paid', 50);
CREATE VIEW paid_orders AS SELECT id, total FROM orders WHERE status = 'paid';
```

```sql fails
COPY paid_orders TO STDOUT (FORMAT csv, HEADER);
```

```sql works
COPY (SELECT * FROM paid_orders ORDER BY id) TO STDOUT (FORMAT csv, HEADER);
```

The query also lets you choose the order of the rows. A `COPY` of a table gives them as they lie on the disk.

In `psql`, `\copy (SELECT * FROM paid_orders) TO 'paid.csv' CSV HEADER` does the same and writes the file on your own machine.

## A partitioned table

It holds no rows itself, only its partitions do. Up to Postgres 18 it needs the same brackets:

```sql setup
CREATE TABLE events (id integer, day date) PARTITION BY RANGE (day);
CREATE TABLE events_2026 PARTITION OF events FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
INSERT INTO events VALUES (1, '2026-01-10');
```

```sql fails to=18
COPY events TO STDOUT (FORMAT csv);
```

Postgres 19 accepts it:

```sql works from=19
COPY events TO STDOUT (FORMAT csv);
```

```sql works
COPY (SELECT * FROM events) TO STDOUT (FORMAT csv);
```

If you copy one partition after the other in a script, a new partition is easily forgotten. The query over the parent never forgets one.

## Into a view

The other direction has no brackets, and Postgres does not pass the rows on to the table below:

```sql fails
COPY paid_orders FROM STDIN (FORMAT csv);
4,80
\.
```

The hint speaks of a trigger that stores each row for the view. For a single import that is a lot of work. Load the rows into a helper table and insert from there:

```sql works
CREATE TEMP TABLE import (id integer, total integer);
COPY import FROM STDIN (FORMAT csv);
4,80
\.
INSERT INTO orders SELECT id, 'paid', total FROM import;
SELECT * FROM paid_orders ORDER BY id;
```
