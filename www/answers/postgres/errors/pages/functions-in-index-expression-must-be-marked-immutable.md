---
title: functions in index expression must be marked IMMUTABLE
description: The result of the expression depends on the time zone, the clock or another setting. How to index a date safely, and the fix that breaks answers.
message: functions in index expression must be marked IMMUTABLE | functions in index predicate must be marked IMMUTABLE
kind: migration
related: generation-expression-is-not-immutable, data-type-has-no-default-operator-class
---
**The expression can give another result tomorrow or in another session, so an index on it would be wrong.** For a date
from a `timestamptz`, the reason is the time zone. Write the zone into the expression.

```sql setup
CREATE TABLE events (id integer PRIMARY KEY, created_at timestamptz);
INSERT INTO events VALUES (1, '2026-03-01 23:30:00+00'), (2, '2026-03-02 08:00:00+00');
```

```sql fails
CREATE INDEX events_day ON events ((created_at::date));
```

The first event was on March 1 in London and on March 2 in Tokyo. Which day the cast gives depends on the
`timezone` of the session. With a fixed zone there is one answer:

```sql works
CREATE INDEX events_day ON events (((created_at AT TIME ZONE 'UTC')::date));
```

Your query has to use the same expression, or the index is not used:

```sql works
SET enable_seqscan = off;
EXPLAIN (COSTS OFF) SELECT * FROM events WHERE (created_at AT TIME ZONE 'UTC')::date = '2026-03-02';
RESET enable_seqscan;
```

## Often you need no expression

A plain index on the column also finds one day, if you ask for a range:

```sql works
CREATE INDEX events_created_at ON events (created_at);
SELECT id FROM events
WHERE created_at >= '2026-03-02 00:00:00+00' AND created_at < '2026-03-03 00:00:00+00';
```

## The clock in the WHERE part

People want an index on the last 30 days only. Rows would have to leave it as time goes by, and nothing does that:

```sql fails
CREATE INDEX events_recent ON events (id) WHERE created_at > now() - interval '30 days';
```

Use a fixed date and make a new index now and then:

```sql works
CREATE INDEX events_recent ON events (id) WHERE created_at > '2026-01-01 00:00:00+00';
```

## Do not wrap it in your own function

You can write a function around the cast and call it `IMMUTABLE`. Postgres believes you, and then the index lies:

```sql works
SET timezone = 'UTC';
CREATE FUNCTION day_of(timestamptz) RETURNS date IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RETURN $1::date; END';
CREATE INDEX events_wrong ON events (day_of(created_at));
SET timezone = 'Asia/Tokyo';
SET enable_seqscan = off;
SELECT count(*) AS with_the_index FROM events WHERE day_of(created_at) = '2026-03-02';
SET enable_seqscan = on;
SET enable_indexscan = off;
SET enable_bitmapscan = off;
SELECT count(*) AS without_it FROM events WHERE day_of(created_at) = '2026-03-02';
```

The same question has two answers, and which one you get depends on the plan.

A function that really only calculates with its arguments is another case. Postgres does not look inside a PL/pgSQL function and refuses it until
you mark it. There, `ALTER FUNCTION ... IMMUTABLE` is right.
