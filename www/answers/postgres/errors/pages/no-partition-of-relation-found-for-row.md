---
title: no partition of relation "events" found for row
description: The table is split into parts, and no part takes this value. Often the next month was never made, or the last day of a range is missing.
message: no partition of relation "%s" found for row
kind: data
related: violates-partition-constraint, range-lower-bound-must-be-less-than-or-equal
---
**`events` is split into partitions, and there is none for this value. `DETAIL` shows the value.** Make the missing partition. If this came
overnight, look at the job that makes new partitions. It has probably stopped.

```sql setup
CREATE TABLE events (id integer, day date) PARTITION BY RANGE (day);
CREATE TABLE events_2026_01 PARTITION OF events FOR VALUES FROM ('2026-01-01') TO ('2026-01-31');
```

```sql fails
INSERT INTO events VALUES (1, '2026-01-31');
```

## The end does not belong to the part

This partition was meant for all of January. But `TO` names the first value that is no longer in it, so January 31 has no place.
The end has to be the first day of the next month:

```sql works
ALTER TABLE events DETACH PARTITION events_2026_01;
ALTER TABLE events ATTACH PARTITION events_2026_01 FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
INSERT INTO events VALUES (1, '2026-01-31');
```

See what you have:

```sql works
SELECT c.relname, pg_get_expr(c.relpartbound, c.oid) AS takes
FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
WHERE i.inhparent = 'events'::regclass;
```

## A default partition

It takes everything that has no other place, so no insert fails any more:

```sql works
CREATE TABLE events_other PARTITION OF events DEFAULT;
INSERT INTO events VALUES (2, '2026-02-15');
SELECT tableoid::regclass AS stored_in, * FROM events ORDER BY id;
```

It is a net and not a plan. Once a row for February lies in it, you cannot simply add a partition for February. The rows have to
move first. So watch that it stays empty:

```sql works
SELECT count(*) FROM events_other;
```

## An empty value

A row without a day has no place in a range either, and only a default partition takes it. `NOT NULL` on the column does not give a
better message, because Postgres looks for the partition first:

```sql fails
CREATE TABLE visits (day date NOT NULL) PARTITION BY RANGE (day);
INSERT INTO visits VALUES (NULL);
```

So if `DETAIL` shows `(null)`, do not make a partition. Look for the place in your app that forgets the date.
