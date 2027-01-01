---
title: new row for relation "events_2026_01" violates partition constraint
description: The row was written straight into a partition where it does not belong. Write to the parent table, and Postgres finds the right one.
message: new row for relation "%s" violates partition constraint
kind: data
related: no-partition-of-relation-found-for-row, violates-check-constraint
---
**The statement names one partition directly, and the row belongs into another one.** Use the name of the parent table. Postgres then puts
the row where it belongs.

```sql setup
CREATE TABLE events (id integer, day date) PARTITION BY RANGE (day);
CREATE TABLE events_2026_01 PARTITION OF events FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
CREATE TABLE events_2026_02 PARTITION OF events FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
INSERT INTO events VALUES (1, '2026-01-10');
```

```sql fails
INSERT INTO events_2026_01 VALUES (2, '2026-02-03');
```

```sql works
INSERT INTO events VALUES (2, '2026-02-03');
SELECT tableoid::regclass AS stored_in, * FROM events ORDER BY id;
```

## An update cannot move a row out

The same rule stops an update that would push a row over the border, if it names the partition:

```sql fails
UPDATE events_2026_01 SET day = '2026-02-10' WHERE id = 1;
```

Through the parent, the row moves to the other partition by itself:

```sql works
UPDATE events SET day = '2026-02-10' WHERE id = 1;
SELECT tableoid::regclass AS stored_in, * FROM events ORDER BY id;
```

## Why code writes to a partition at all

Import tools sometimes do it to save the short search for the right one. Then the tool has to know the borders as well as
Postgres does. Time zones are the usual gap: a tool that works out the month in local time, and a table that is split
in UTC, do not agree about the last hours of a month.

If the row is right and the border is wrong, look at the borders:

```sql works
SELECT pg_get_partition_constraintdef('events_2026_01'::regclass);
```
