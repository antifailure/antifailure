---
title: unit "hour" not supported for type date
description: date_trunc and extract know a fixed list of units, and each type has only some of them. What the two messages mean and how to get your own unit.
message: unit "%s" not supported for type %s | unit "%s" not recognized for type %s
kind: query
related: timestamps-cannot-be-binned-into-months, invalid-input-syntax-for-type-interval, time-zone-not-recognized
---
**"Not recognized" means that Postgres does not know the word. "Not supported" means that it knows the word, but this type
has no such part.** A `date` has no hours, for example. Check the spelling, or cast the value to a `timestamp`.

```sql fails
SELECT extract(hour FROM date '2026-03-01');
```

If a query asks for the hour of a date, ask where the time went. The column may be a `date` by mistake, and a cast only
brings back midnight:

```sql works
SELECT extract(hour FROM timestamp '2026-03-01 14:30') AS hour, extract(hour FROM date '2026-03-01'::timestamp) AS midnight;
```

The older `date_part` hides this. It turns the date into a timestamp by itself and answers 0:

```sql works
SELECT date_part('hour', date '2026-03-01');
```

## A word that Postgres does not know

```sql fails
SELECT date_trunc('fortnight', timestamp '2026-03-18 14:30');
```

The unit of `date_trunc` often comes from a menu in the app. These work, and a plural is fine as well:

```sql works
SELECT unit, date_trunc(unit, timestamp '2026-05-20 14:30')
FROM unnest(ARRAY['hour', 'day', 'weeks', 'month', 'quarter', 'year']) AS unit;
```

A unit from the outside can only cause this error and no harm, as long as you pass it as a parameter.

## Two weeks, fifteen minutes

For steps that have no name, use `date_bin`. It counts from a start that you choose:

```sql works
SELECT date_bin('14 days', timestamp '2026-03-18 14:30', timestamp '2026-01-05') AS two_weeks,
       date_bin('15 minutes', timestamp '2026-03-18 14:38', timestamp '2026-01-05') AS quarter_hour;
```
