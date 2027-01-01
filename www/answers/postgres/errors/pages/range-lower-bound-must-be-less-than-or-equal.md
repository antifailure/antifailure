---
title: range lower bound must be less than or equal to range upper bound
description: A range starts after it ends, usually because a form sent the two dates the wrong way round. How to swap them, refuse them or find them.
message: range lower bound must be less than or equal to range upper bound
kind: data
related: malformed-range-literal, conflicting-key-value-violates-exclusion-constraint, violates-check-constraint
---
**The start of the range lies after its end.** Check the two values when they come in, and swap or refuse them. The error often
appears long after that, because two single columns accept anything and only the range looks at both.

```sql setup
CREATE TABLE bookings (id integer PRIMARY KEY, starts date, ends date);
INSERT INTO bookings VALUES (1, '2026-03-01', '2026-03-05'), (2, '2026-03-20', '2026-03-10');
```

The question is who is there on March 4, and booking 2 has nothing to do with it. It still stops the query:

```sql fails
SELECT id FROM bookings WHERE daterange(starts, ends) @> date '2026-03-04';
```

## Find the rows and repair them

```sql works
SELECT * FROM bookings WHERE starts > ends;
```

If you are sure that they are only swapped:

```sql works
UPDATE bookings SET starts = ends, ends = starts WHERE starts > ends RETURNING *;
SELECT id FROM bookings WHERE daterange(starts, ends) @> date '2026-03-04';
```

An update reads all old values first, so this really swaps them.

## Stop new ones

```sql works
ALTER TABLE bookings ADD CONSTRAINT starts_before_end CHECK (starts <= ends);
```

## The last day

A range leaves its end out unless you say otherwise. A booking for one day is then empty, and it is not an error:

```sql works
SELECT daterange('2026-03-01', '2026-03-01') AS without_end,
       daterange('2026-03-01', '2026-03-01', '[]') AS with_end;
```

An empty range contains nothing and overlaps with nothing. So use `'[]'` if the last day counts. For days, Postgres then
writes the day after as the end, which means the same.
